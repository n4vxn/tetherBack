# Device Compatibility

TetherBack binaries are fat `armv6` + `armv7` Mach-O files built with
`-miphoneos-version-min=3.1.3`. The host installer checks the device model,
iOS version, and CPU architecture before uploading. It accepts 32-bit iOS 3.1
through 9.3.6 and rejects iOS 10+, arm64/arm64e, and unsupported CPU subtypes.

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
- AFC2 is not supported because iOS 3-9 lockdownd requires legacy TLS
  renegotiation.

## Built for, but not hardware-tested

These are within the current build target but have not been validated on real
hardware. Treat them as experimental.

| Family | Architecture | iOS range |
|---|---|---|
| iPhone 2G/3G | armv6 | 3.1 - 4.2.1 |
| iPod touch 2G | armv6 | 3.1 - 4.2.1 |
| iPhone 3GS/4/4S | armv7 | 3.1 - 6.1.6 |
| iPod touch 3G/4G | armv7 | 3.1 - 6.1.6 |
| iPad 1/2/3 | armv7 | 3.2 - 6.1.6 |
| iPhone 4S | armv7 | 7.0 - 9.3.6 |
| iPhone 5/5c | armv7s | 7.0 - 9.3.6 |
| iPad 2/3/4 | armv7 / armv7s | 7.0 - 9.3.6 |
| iPad mini 1 | armv7 | 7.0 - 9.3.6 |
| iPod touch 5G | armv7 | 7.0 - 9.3.5 |

The iOS 9 rows were verified statically against the iPhone 4S 9.3.6 IPSW
(`13G37`): SystemConfiguration and CFNetwork still export the reachability and
proxy symbols, CaptiveNetwork lives in PrivateFrameworks, and SpringBoard uses
the iOS 7-9 `SBWiFiManager` selector names. iOS 7+ app containers cannot read
`/var/mobile/Media/TetherBack`, so the active tunnel is published through
Darwin notify, with a configd `State:/Network/Global/Proxies` fallback, instead.
These rows still need live hardware testing.

Requirements for untested targets:

- jailbroken and rootful
- 32-bit `armv6`, `armv7`, `armv7f`, or `armv7s`
- OpenSSH installed and listening on port 22
- MobileSubstrate or a compatible substrate implementation
- On iOS 9.3.6 cellular models, Phoenix is semi-untethered; re-run it after
  reboot and turn Cellular Data off while tethering

Before claiming support, verify at minimum:

- `TetherBack.dylib` loads without Safe Mode
- `tetherbackd` starts and listens
- reachability/proxy state appears in `scutil`
- Safari HTTPS works
- Wi-Fi-required apps see the TetherBack association
- a background `NSURLSession` download works through `nsurlsessiond`
- unplug/replug and host exit restore state
- on cellular models, tethering still works with Cellular Data enabled and disabled

## Not supported

- Stock, non-jailbroken devices
- iOS 10.0 and newer
- arm64 / arm64e
- rootless `/var/jb` layouts
- iOS 1.x - 3.0

The installer rejects unsupported versions/architectures before upload. Model
names may display as `unknown` for newer product IDs; this is cosmetic and does
not affect the tunnel if the device otherwise passes preflight.
