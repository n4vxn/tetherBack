# Installation

## Requirements

Host:

- Go 1.22+ (not needed when using a prebuilt binary)
- macOS: built-in `usbmuxd`, no extra setup
- Linux: `usbmuxd` installed and running, with the device paired
- Windows: iTunes or Apple Devices running (Apple Mobile Device Service on
  `127.0.0.1:27015`). This path compiles cleanly but has not been tested on
  hardware.
- A device already paired with the host

Device:

- Jailbroken, rootful 32-bit iOS 3.1 through 9.3.6 device (see
  [compatibility](compatibility.md))
- OpenSSH installed and listening on port 22. This is required: TetherBack
  installs and bootstraps over USB SSH.
- MobileSubstrate is optional but recommended

Rebuilding the device package (optional):

- macOS with the iPhoneOS 3.1.3 SDK
- `clang`
- `ldid` (optional but recommended for signing)

## Build

The device package is already embedded in `pkg/installer/assets/`, so building
the host is enough. Prebuilt host binaries are on the
[Releases](https://github.com/n4vxn/tetherBack/releases) page.

```sh
go build -o build/tetherback ./cmd/tetherback
```

To rebuild the device package as well (macOS and the 3.1.3 SDK only):

```sh
./scripts/build_device.sh
./scripts/package_deb.sh
go build -o build/tetherback ./cmd/tetherback
```

Outputs:

```text
build/tetherback
build/com.n4vxn.tetherback_1.0_iphoneos-arm.deb
```

`package_deb.sh` refreshes the embedded package at
`pkg/installer/assets/`, so build the host binary after it.

## OpenSSH is required

TetherBack installs over USB SSH on port 22. OpenSSH must already be installed
on the device before the installer can run.

If the device has working Wi-Fi, install OpenSSH from Cydia first. If there is
no working Wi-Fi, boot an SSH Ramdisk with
[Legacy iOS Kit](https://github.com/LukeZGD/Legacy-iOS-Kit) and install OpenSSH
from the ramdisk. You can also copy
`com.n4vxn.tetherback_1.0_iphoneos-arm.deb` to
`/mnt1/var/root/Media/Cydia/AutoInstall/` from the ramdisk so Cydia installs it
on the next boot. Then reboot into normal iOS and run `tetherback`.

## Connect

1. Prepare the host USB layer: macOS works out of the box, Linux needs
   `usbmuxd` running, and Windows needs iTunes or Apple Devices installed
   (experimental, untested).
2. Plug in the jailbroken device, unlock it, and tap **Trust** if prompted.
3. Run `./build/tetherback` and accept the USB install prompt if TetherBack is
   not installed yet. Enter the device root SSH password when asked (default
   `alpine`).
4. Turn Wi-Fi off on the device, then open
   `http://tetherback.test/ca.mobileconfig` in Safari once to trust HTTPS.

## Install over USB

The recommended path is the guided TUI:

```sh
./build/tetherback
```

If the daemon is missing, it asks before installing and uses your SSH password
when needed.

Explicit install:

```sh
./build/tetherback install --ssh-password <root-password>
```

Tier selection:

```sh
./build/tetherback install --tier ssh
```

`auto` uses USB SSH. Make sure OpenSSH is installed first as described above.

## Manual install

```sh
scp build/com.n4vxn.tetherback_1.0_iphoneos-arm.deb root@<device>:/tmp/
ssh root@<device> "dpkg -i /tmp/com.n4vxn.tetherback_1.0_iphoneos-arm.deb"
```

Or place the package in:

```text
/var/root/Media/Cydia/AutoInstall/
```

and reboot the device.

## Trust the local CA

With the tunnel running, open this in Safari on the device:

```text
http://tetherback.test/ca.mobileconfig
```

Install the profile once. Without it, `--tls-proxy` HTTPS fails certificate
verification. Raw mode does not require the profile.

## Run

```sh
./build/tetherback
```

or:

```sh
./build/tetherback run --tls-proxy
```

The host must remain running while using the device. Closing it restores the
device's original network state. If the device is unplugged, the host keeps
retrying and reconnects when it returns.

`run` uses saved settings from `~/.tetherback/config.json` when a flag is not
given. `--tls-proxy`, `--no-rewrite`, `--max-image`, and `--adblock` override
them for that run and update the saved values.

## Settings and history

- Settings: `~/.tetherback/config.json`
- Sessions: `~/.tetherback/history.json`
- Ad/tracker blocking, content rewriting, and image downscaling can be toggled
  from the TUI; the choice persists across runs.
- The same values can be changed without the TUI:

```sh
tetherback config
tetherback config set adblock off
tetherback config set rewrite on
tetherback config set max-image 1024
tetherback history
tetherback history --json
```

## Uninstall

```sh
ssh root@<device> "dpkg -r com.n4vxn.tetherback"
```

The package removes the daemon, LaunchDaemon, tweak, CA copy, and state
directory, and restores configd state.
