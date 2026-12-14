# TetherBack

**TetherBack** gives jailbroken legacy iOS devices (iOS 3 to 9) internet access over a USB cable, no Wi-Fi required.

Run one command on your computer, plug in your device, and browse or use apps normally, even if the device's Wi-Fi is turned off or broken.

## What it does

- **USB reverse tethering**: share your computer's internet over the USB cable with Wi-Fi off.
- **Modern web support**: handles modern HTTPS and web compatibility on your computer so legacy Safari and apps still work.
- **Raw TCP and real DNS**: Mail, SSH, git, curl, IRC, and games that open their own sockets are routed through the host too, with real DNS answers instead of a local placeholder.
- **Terminal TLS trust**: while the tunnel is active, the host CA is installed into the device trust store so curl, apt, and git verify HTTPS.
- **Zero-Wi-Fi USB setup**: installs onto the device directly over USB.

## Raw TCP, DNS, and terminal HTTPS

The tweak routes raw IPv4 TCP connections through the device's local SOCKS5
port, which the host relays (and TLS-terminates for legacy clients). DNS is
forwarded over USB to the host resolver, so applications get real A, MX, TXT,
and SRV answers.

While connected, `tetherbackd` installs the host CA into `/etc/ssl/certs` and
appends it to the system bundle. Uninstalling the package removes it again.
STARTTLS upgrades that begin in plaintext (for example IMAP on port 143) still
go end-to-end and may fail against modern servers; IMAPS/SMTPS work.

> **Security note:** the installed root CA is a local interception CA. It exists
> only so legacy clients can reach modern TLS through the tunnel. Remove it by
> uninstalling TetherBack; do not export or reuse this CA outside the device.

## How it works

```text
App / Safari / Cydia
        │  configd proxy: 127.0.0.1:8080
        ▼
   tetherbackd (device)
        │  usbmuxd over USB
        ▼
   tetherback (host)
        │  TLS, HTTP/2, decompression, image pipeline
        ▼
     the internet
```

The device daemon writes reachability and proxy keys into configd while the
host session is alive. When the host is closed, the original state is restored.
The device needs a jailbreak, root, and OpenSSH so the host can install the
package over USB.

## Supported devices

**Tested on real hardware**

- **iPod touch 1G** (`iPhone OS 3.1.3`, jailbroken with OpenSSH): USB install, USB tunnel, Safari HTTPS (Wi-Fi off), Cydia refresh, unplug/replug recovery, and clean exit verified. USB SSH is the only install transport.

**Experimental (built for, not yet tested on hardware)**

- Jailbroken 32-bit rootful devices on **`iOS 3.1 to 9.3.6`** (`armv6` / `armv7` / `armv7s`) with OpenSSH:
  - iOS 3.1 to 6.1.6: `iPhone 2G`, `3G`, `3GS`, `4`, `4S`; `iPod touch 2G`, `3G`, `4G`; `iPad 1`, `2`, `3`
  - iOS 7.0 to 9.3.6: `iPhone 4` (7.1.2), `4S`, `5`, `5c`; `iPad 2`, `3`, `4`, `mini 1`; `iPod touch 5G` (9.3.5)
- Checked statically against the iPhone 4S (9.3.6) IPSW, not live-tested on iOS 4-9 hardware yet. On cellular models, turn Cellular Data off while tethering.

> **Testing one of these devices?** Please open an issue with the result, even if it works. Include the device model, iOS version, install method, and a sanitized `doctor --report` output. See [Reporting issues](#reporting-issues).

**Not supported**

- Non-jailbroken (stock) devices
- `iOS 10 and newer`, `arm64`/`arm64e`, or rootless (`/var/jb`) jailbreaks
- `iOS 1.x to 3.0`

See [docs/compatibility.md](docs/compatibility.md) for details.

## Quick start

The host builds from the same Go source on macOS, Linux, and Windows. The
device package is already embedded, so you do not need the iOS SDK.

Prebuilt host binaries are on the
[Releases](https://github.com/n4vxn/tetherBack/releases) page.

```sh
go build -o build/tetherback ./cmd/tetherback
./build/tetherback
```

### Connect

1. Prepare the host USB layer: macOS works out of the box, Linux needs
   `usbmuxd` running, and Windows needs iTunes or Apple Devices installed
   (experimental, untested).
2. Plug in the jailbroken device, unlock it, and tap **Trust** if prompted.
3. Run `./build/tetherback` and accept the USB install prompt if TetherBack is
   not installed yet. Enter the device root SSH password when asked (default
   `alpine`).
4. Turn Wi-Fi off on the device, then open
   `http://tetherback.test/ca.mobileconfig` in Safari once to trust HTTPS.

### OpenSSH is required

TetherBack installs and bootstraps over USB SSH on port 22, so OpenSSH must
already be installed on the jailbroken device.

- If the device has working Wi-Fi, install OpenSSH from Cydia first.
- If there is no working Wi-Fi, boot an SSH Ramdisk with
  [Legacy iOS Kit](https://github.com/LukeZGD/Legacy-iOS-Kit) and install
  OpenSSH from the ramdisk. You can also copy
  `com.n4vxn.tetherback_1.0_iphoneos-arm.deb` to
  `/mnt1/var/root/Media/Cydia/AutoInstall/` from the ramdisk so Cydia installs
  it on the next boot. Then reboot into normal iOS and run `tetherback`.

TetherBack reconnects automatically if the cable is removed and plugged back
in. Settings such as ad/tracker blocking, content rewriting, and image
downscaling are saved in `~/.tetherback/config.json`, and completed sessions
are kept in `~/.tetherback/history.json` and shown in the History tab. Command
flags override saved settings for that run and become the new saved values.

Scriptable equivalents:

```sh
./build/tetherback install --ssh-password <device-root-password>
./build/tetherback run --tls-proxy
./build/tetherback doctor
./build/tetherback history
./build/tetherback config
./build/tetherback config set adblock off
./build/tetherback dns --adblock
```

### Requirements

- A jailbroken, rootful 32-bit iOS 3.1-9.3.6 device with OpenSSH on port 22.
- Go 1.24 or newer to build the host binary.
- macOS, Linux (`usbmuxd`), or Windows (iTunes/Apple Devices, experimental).

### Uninstall

Over USB SSH (forward the device port with `iproxy` when Wi-Fi is off):

```sh
iproxy 2222 22
ssh -p 2222 root@127.0.0.1 "dpkg -r com.n4vxn.tetherback"
```

The package stops the daemon, restores the original proxy and reachability
state, removes the TetherBack CA from `/etc/ssl/certs`, and strips its entries
from the system certificate bundle.

### Rebuild the device package (optional)

Only needed if you change the daemon or tweak. Requires macOS with the
iPhoneOS 3.1.3 SDK, `clang`, and optionally `ldid`:

```sh
./scripts/build_device.sh
./scripts/package_deb.sh
go build -o build/tetherback ./cmd/tetherback
```

`package_deb.sh` refreshes the package embedded in `pkg/installer/assets/`, so
build the host binary after it.

## Project layout

```text
cmd/tetherback/   host CLI and interactive dashboard
internal/         proxy, mux, config, history, host logs, reports
pkg/              usbmux client, installer, DNS forwarder
device/           daemon, MobileSubstrate tweak, packaging metadata
scripts/          device build and .deb packaging
```

## Documentation

- [Architecture](docs/architecture.md)
- [Installation](docs/installation.md)
- [Device compatibility](docs/compatibility.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Development](docs/development.md)

## Logs and bug reports

Host diagnostics are always written to `~/.tetherback/tetherback.log`
(capped at about 256 KB), including install output, USB errors, TLS failures,
and session disconnects. The device logs stay in
`/var/mobile/Media/TetherBack/tetherbackd.log` and `tweak.log`.

Generate a sanitized report you can paste into a GitHub issue:

```sh
./build/tetherback doctor --report
./build/tetherback doctor --report --save
./build/tetherback doctor --report --copy
```

The TUI **Doctor** tab also has `[c]` to save `~/.tetherback/report.md` and
copy the report to the host clipboard. The report includes host/build details,
saved settings, a device profile and device log tail collected over USB SSH
when available, and the last 40 lines of the host and device logs.

Reports are sanitized by default: visited URLs are redacted, local usernames
are masked, device UDIDs are truncated, and SSH passwords are never included.
Review the report once more before posting it publicly.

## Reporting issues

Experimental results are especially useful. Open an issue at
[github.com/n4vxn/tetherBack/issues](https://github.com/n4vxn/tetherBack/issues/new)
and include:

1. Device model and identifier, for example `iPhone4,1` or `iPod1,1`.
2. iOS version and build, for example `9.3.6 (13G37)`.
3. Jailbreak and substrate, for example Phoenix, Cydia Substrate, or Substitute.
4. Host OS, architecture, and TetherBack version.
5. Exact action that failed, such as install, Safari, App Store, reconnect, or uninstall.
6. Expected behavior and actual behavior.
7. Whether Wi-Fi, Cellular Data, OpenSSH, and the host tunnel were on or off.
8. A sanitized `doctor --report` file, attached or pasted as Markdown.

Generate the report:

```sh
./build/tetherback doctor --report --save
```

Or open the TUI **Doctor** tab and press `[c]`. The report is written to
`~/.tetherback/report.md` and copied to the host clipboard when available.

If the report cannot be generated, attach `~/.tetherback/tetherback.log` and,
when reachable, `/var/mobile/Media/TetherBack/tetherbackd.log` and
`/var/mobile/Media/TetherBack/tweak.log`.

The report redacts visited URLs, masks local usernames, and truncates UDIDs.
Never paste your SSH password or a command line containing `--ssh-password`.
Review the report once more before posting it publicly.

## Screenshot

<img src="docs/tui.png" width="720" alt="TetherBack interactive dashboard">
