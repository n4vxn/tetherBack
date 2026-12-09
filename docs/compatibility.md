# Device Compatibility

TetherBack binaries are fat `armv6` + `armv7` Mach-O files built with
`-miphoneos-version-min=3.1.3`. The host installer checks the device model,
iOS version, and CPU architecture before uploading.

## Tested on hardware

| Device | Identifier | iOS | Arch | Status |
|---|---|---|---|---|
| iPod touch 1G | `iPod1,1` | 3.1.3 (7E18) | armv6 | **Verified** |

Verified on that device:

- USB discovery and tunnel
- configd reachability/proxy state
- Safari HTTPS with Wi-Fi off
- local CA profile trust
- Cydia refresh (live repos; dead default repos still show errors)
- clean host exit and state restore
- unplug/replug reconnect
- USB SSH installation

Known limitations on this target:

- USB SSH on port 22 is required: OpenSSH must be installed before TetherBack
  can be installed.
- If OpenSSH is missing and Wi-Fi is unavailable, boot an SSH Ramdisk with
  [Legacy iOS Kit](https://github.com/LukeZGD/Legacy-iOS-Kit) to install it,
  then reboot into normal iOS.
- AFC2 is not supported because iOS 3-6 lockdownd requires legacy TLS
  renegotiation.

## Built for, but not hardware-tested

These are within the current build target but have not been validated on real
hardware. Treat them as experimental.

| Family | Architecture | iOS range |
|---|---|---|
| iPhone 2G/3G | armv6 | 3.1 - 4.2.1 |
| iPod touch 2G | armv6 | 3.1 - 4.2.1 |
| iPhone 3GS/4/4S | armv7 | 3.1 - 6.1.6 (4S typically 5-6) |
| iPod touch 3G/4G | armv7 | 3.1 - 6.1.6 |
| iPad 1/2/3 | armv7 | 3.2 - 6.1.6 |

Requirements for untested targets:

- jailbroken and rootful
- 32-bit armv6 or armv7
- OpenSSH installed and listening on port 22
- MobileSubstrate for the optional hook fallback

Before claiming support, verify at minimum:

- `TetherBack.dylib` loads without Safe Mode
- `tetherbackd` starts and listens
- reachability/proxy state appears in `scutil`
- Safari HTTPS works
- unplug/replug and host exit restore state

## Not supported

- Stock, non-jailbroken devices
- iOS 7.0 and newer
- arm64 / arm64e
- rootless `/var/jb` layouts
- armv7s-only devices such as iPhone 5
- iOS 1.x - 3.0

The installer rejects unsupported versions/architectures before upload. Model
names may display as `unknown` for newer product IDs; this is cosmetic and does
not affect the tunnel if the device otherwise passes preflight.
