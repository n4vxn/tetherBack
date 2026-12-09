# TetherBack

**TetherBack** gives jailbroken legacy iOS devices (iOS 3.1 to 9.3.6) internet access over a USB cable, no Wi-Fi required.

Run one command on your computer, plug in your device, and browse or use apps normally, even if the device's Wi-Fi is turned off or broken.

## What it does

- **USB reverse tethering**: share your computer's internet over the USB cable with Wi-Fi off.
- **Modern web support**: handles modern HTTPS and web compatibility on your computer so legacy Safari and apps still work.
- **Zero-Wi-Fi USB setup**: installs onto the device directly over USB.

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
  - iOS 7.0 to 9.3.6: `iPhone 4S`, `iPhone 5`, `5c`; `iPad 2`, `3`, `4`; `iPad mini 1`; `iPod touch 5G` (9.3.5)
- The iOS 7.0 to 9.3.6 target is built for 32-bit devices, including the cellular A5/A5X models. It was statically verified against the iPhone 4S 9.3.6 IPSW and is not live-tested yet.
- Phoenix on iOS 9.3.6 is semi-untethered: re-run Phoenix after a reboot. Turn Cellular Data off on cellular models while tethering.

**Not supported**

- Non-jailbroken (stock) devices
- `iOS 10.0+`, `arm64`/`arm64e`, or rootless (`/var/jb`) jailbreaks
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

## Documentation

- [Architecture](docs/architecture.md)
- [Installation](docs/installation.md)
- [Device compatibility](docs/compatibility.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Development](docs/development.md)

## Screenshot

<img src="docs/tui.png" width="720" alt="TetherBack interactive dashboard">
