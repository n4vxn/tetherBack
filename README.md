# TetherBack

**TetherBack** gives jailbroken legacy iOS devices (iOS 3 to 6) internet access over a USB cable, no Wi-Fi required.

Run one command on your computer, plug in your device, and browse or use apps normally, even if the device's Wi-Fi is turned off or broken.

## What it does

- **USB reverse tethering**: share your computer's internet over the USB cable with Wi-Fi off.
- **Modern web support**: handles modern HTTPS and web compatibility on your computer so legacy Safari and apps still work.
- **Zero-Wi-Fi USB setup**: installs onto the device directly over USB.
- **Interactive terminal UI and CLI**: plug-and-play dashboard with optional scriptable commands and ad blocking.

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
The device needs a jailbreak, root, and a way to install the package (USB SSH,
or AFC2 on devices where it works).

## Supported devices

### Tested on real hardware

- **iPod touch 1G** (`iPod1,1`), iPhone OS **3.1.3 (7E18)**, armv6, jailbroken,
  OpenSSH installed.
- Tested paths: USB tunnel, Safari HTTPS with Wi-Fi off, Cydia refresh,
  unplug/replug recovery, clean host exit.
- AFC2 and lockdownd preflight are **not** working reliably on this firmware;
  USB SSH is the tested install path.

### Built for, but not yet hardware-tested

- Jailbroken rootful 32-bit devices on **iOS 3.1 - 6.1.6**, armv6 or armv7,
  with OpenSSH (recommended) or AFC2.
- This includes common armv6 devices (iPhone 2G/3G, iPod touch 1G/2G) and
  armv7 devices (iPhone 3GS/4/4S, iPod touch 3G/4G, iPad 1-3) where the
  installed iOS version is compatible.
- These targets compile as a fat `armv6` + `armv7` Mach-O but have not been
  validated on hardware. Treat them as experimental.

### Not supported

- Stock / non-jailbroken devices.
- iOS 7 and newer, arm64/arm64e, and rootless (`/var/jb`) devices.
- iOS 1.x - 3.0 (firmware and SDK minimums).
- armv7s-only devices (for example iPhone 5).

See [docs/compatibility.md](docs/compatibility.md) for details.

## Quick start

```sh
go build -o build/tetherback ./cmd/tetherback
./scripts/build_device.sh
./scripts/package_deb.sh
./build/tetherback
```

The TUI waits for a USB device, offers to install the embedded package if the
daemon is missing, and then shows a live dashboard.

Scriptable equivalents:

```sh
./build/tetherback install --ssh-password <device-root-password>
./build/tetherback run --tls-proxy
./build/tetherback doctor
./build/tetherback dns --adblock
```

Once the tunnel is running, install the CA profile once by opening this on the
device:

```text
http://tetherback.test/ca.mobileconfig
```

## Documentation

- [Architecture](docs/architecture.md)
- [Installation](docs/installation.md)
- [Device compatibility](docs/compatibility.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Development](docs/development.md)

## Screenshot

<img src="docs/tui.png" width="720" alt="TetherBack interactive dashboard">
