# Installation

## Requirements

Host:

- Go 1.22+
- macOS or Linux with `usbmuxd` (Windows support exists at the transport
  layer but is untested)
- A device already paired with the host

Device:

- Jailbroken, rootful 32-bit iOS device (see
  [compatibility](compatibility.md))
- OpenSSH recommended; AFC2 works only on firmware where lockdownd permits it
- MobileSubstrate is optional but recommended

Build requirements for the device package:

- iPhoneOS 3.1.3 SDK
- `clang`
- `ldid` (optional but recommended for signing)

## Build

```sh
go build -o build/tetherback ./cmd/tetherback
./scripts/build_device.sh
./scripts/package_deb.sh
```

Outputs:

```text
build/tetherback
build/com.n4vxn.tetherback_1.0_iphoneos-arm.deb
```

`package_deb.sh` also refreshes the embedded package at
`pkg/installer/assets/`.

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
./build/tetherback install --tier afc2
```

`auto` tries SSH first, then AFC2. AFC2 is unreliable on some firmware,
including the tested iPhone OS 3.1.3 device. USB SSH is the stable path.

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

With the tunnel running, open this on the device:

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
device's original network state.

## Uninstall

```sh
ssh root@<device> "dpkg -r com.n4vxn.tetherback"
```

The package removes the daemon, LaunchDaemon, tweak, CA copy, and state
directory, and restores configd state.
