package installer

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"howett.net/plist"
)

// TargetInfo is the device identity used to validate the package before it is
// installed. It is read over the same USB SSH connection that performs the
// install, so no lockdownd session is needed.
type TargetInfo struct {
	UDID            string
	ProductType     string
	ProductVersion  string
	CPUArchitecture string
	BuildVersion    string
}

// ValidateTarget rejects devices that cannot run the armv6/armv7 package.
func (info TargetInfo) ValidateTarget() error {
	if info.ProductType == "" {
		return fmt.Errorf("unable to determine device model")
	}
	if info.ProductVersion != "" {
		major, minor, err := parseVersion(info.ProductVersion)
		if err != nil {
			return fmt.Errorf("unsupported iOS version %q on %s", info.ProductVersion, info.ProductType)
		}
		if major < 3 || (major == 3 && minor < 1) {
			return fmt.Errorf("unsupported iOS %s on %s: TetherBack requires iOS 3.1 or newer", info.ProductVersion, info.ProductType)
		}
		if major >= 10 {
			return fmt.Errorf("unsupported iOS %s on %s: TetherBack targets 32-bit iOS up to 9.3.6", info.ProductVersion, info.ProductType)
		}
	}
	switch info.CPUArchitecture {
	case "", "armv6", "armv7", "armv7f", "armv7s":
		// The package is a fat armv6 + armv7 Mach-O. armv7s devices run the
		// armv7 slice.
	default:
		return fmt.Errorf("unsupported CPU architecture %q on %s", info.CPUArchitecture, info.ProductType)
	}
	return nil
}

func parseVersion(v string) (major, minor int, err error) {
	parts := strings.Split(v, ".")
	if len(parts) > 0 {
		major, err = strconv.Atoi(parts[0])
		if err != nil {
			return 0, 0, err
		}
	}
	if len(parts) > 1 {
		minor, err = strconv.Atoi(parts[1])
		if err != nil {
			return 0, 0, err
		}
	}
	return major, minor, nil
}

// readTargetInfo queries the device over an existing SSH connection.
func readTargetInfo(ctx context.Context, t *sshTarget) (TargetInfo, error) {
	info := TargetInfo{}
	info.ProductType = firstLine(mustRun(ctx, t, "sysctl -n hw.machine"))
	if info.ProductType == "" {
		info.ProductType = firstLine(mustRun(ctx, t, "uname -m"))
	}
	if raw := mustRun(ctx, t, "cat /System/Library/CoreServices/SystemVersion.plist"); raw != "" {
		var values map[string]any
		if _, err := plist.Unmarshal([]byte(raw), &values); err == nil {
			info.ProductVersion, _ = values["ProductVersion"].(string)
			info.BuildVersion, _ = values["ProductBuildVersion"].(string)
		}
	}
	cpuType := strings.TrimSpace(mustRun(ctx, t, "sysctl -n hw.cputype"))
	cpuSubtype := strings.TrimSpace(mustRun(ctx, t, "sysctl -n hw.cpusubtype"))
	info.CPUArchitecture = archName(cpuType, cpuSubtype)
	return info, nil
}

func mustRun(ctx context.Context, t *sshTarget, cmd string) string {
	out, err := t.run(ctx, cmd)
	if err != nil {
		return ""
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// archName maps Darwin CPU type/subtype values to the names used by the
// package and compatibility checks.
func archName(cpuType, cpuSubtype string) string {
	t, err := strconv.Atoi(strings.TrimSpace(cpuType))
	if err != nil {
		return ""
	}
	switch t {
	case 12: // CPU_TYPE_ARM
	case 0x0100000c:
		return "arm64"
	case 0x0200000c:
		return "arm64e"
	default:
		return ""
	}
	s, err := strconv.Atoi(strings.TrimSpace(cpuSubtype))
	if err != nil {
		return ""
	}
	switch s {
	case 6:
		return "armv6"
	case 9:
		return "armv7"
	case 10:
		return "armv7f"
	case 11:
		return "armv7s"
	case 12:
		return "armv7k"
	default:
		return fmt.Sprintf("arm(subtype %d)", s)
	}
}
