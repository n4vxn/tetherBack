# TetherBack

TetherBack gives a jailbroken legacy iOS device internet access over USB.

It is a host-side Go proxy plus a small on-device daemon. The host speaks
usbmuxd directly, terminates modern TLS, decodes modern compression, and
transcodes modern images so that old WebKit can load current websites. The
device-side daemon publishes reachability and proxy state through configd and
bridges local proxy connections over the USB cable.

## What it does

- USB reverse tethering through `usbmuxd` — no Wi-Fi required.
- HTTP proxy and SOCKS5 proxy on the device.
- Modern TLS termination on the host (TLS 1.2/1.3 upstream, legacy-compatible
  TLS on the device side).
- Brotli and Zstd decoding.
- WebP/AVIF to JPEG/PNG transcoding and optional image downscaling.
- Configd-based reachability and proxy state, restored when the host exits.
- Local ad/tracker blocking.
- Interactive TUI and scriptable CLI.
- Guided USB installer: USB SSH first, then AFC2 autoinstall.
- Read-only diagnostics and a DNS forwarder for legacy clients.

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

- Jailbroken rootful 32-bit devices on **iOS 3.1 – 6.1.6**, armv6 or armv7,
  with OpenSSH (recommended) or AFC2.
- This includes common armv6 devices (iPhone 2G/3G, iPod touch 1G/2G) and
  armv7 devices (iPhone 3GS/4/4S, iPod touch 3G/4G, iPad 1–3) where the
  installed iOS version is compatible.
- These targets compile as a fat `armv6` + `armv7` Mach-O but have not been
  validated on hardware. Treat them as experimental.

### Not supported

- Stock / non-jailbroken devices.
- iOS 7 and newer, arm64/arm64e, and rootless (`/var/jb`) devices.
- iOS 1.x – 3.0 (firmware and SDK minimums).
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

## Security

TetherBack performs local TLS interception in `--tls-proxy` mode. Use it only
with your own device and your own host. The CA private key is stored locally in
`~/.tetherback/`.
