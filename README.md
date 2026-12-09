# tetherBack (CableNet)

**USB reverse-tethering + web modernizer for iPod touch 1G / iPhone OS 3.1.3.**

CableNet gives a jailbroken iPod touch 1G full internet access over the
30-pin USB cable with **Wi-Fi completely off**. A pure-Go host process speaks
usbmuxd, multiplexes streams over USB, terminates modern TLS, and rewrites
content so 2009 WebKit can render sites from 2026.

The device side is a tiny C daemon plus a configd dynamic-store network state.
No CydiaSubstrate C-function hooks are required for reachability or proxying.

## Status

Verified on real hardware:

- iPod touch 1G (`iPod1,1`), iPhone OS **3.1.3 (7E18)**, armv6.
- Wi-Fi interface disabled; USB tunnel active.
- `SCNetworkReachability` reports **online** natively through configd keys.
- HTTP and HTTPS load through the host proxy.
- `https://en.wikipedia.org` loaded successfully (261 KB page).
- CA profile trusted by iOS 3.1.3.
- Unplug for 5 seconds -> reachability/proxy state reverts; replug -> automatic
  reconnect and browsing works again.
- Cydia refresh reaches live repos. Remaining Cydia errors come from dead
  default 2009 repositories (ModMyI, ZodTTD, ultrasn0w), not from CableNet.

## How it works

```text
 Safari / CFNetwork / Cydia
          |
          |  configd proxy: 127.0.0.1:8080
          v
      cablenetd (device)
          |
          |  usbmuxd -> USB cable -> mux frames
          v
      cablenet (Go host)
          |
          |  TLS 1.2/1.3 + HTTP/2, Brotli/Zstd, WebP/AVIF -> JPEG
          v
       the internet
```

On the device, `cablenetd` writes a complete configd network state while the
host tunnel is alive:

- `State:/Network/Global/IPv4` -> `PrimaryInterface = lo0`
- `State:/Network/Global/DNS` -> local responder
- `State:/Network/Global/Proxies` -> `127.0.0.1:8080`
- `State:/Network/Service/CableNet/*`
- `State:/Network/Interface/lo0/*`

It also runs a tiny DNS responder on `127.0.0.1:53` so name-based
reachability checks complete instantly. Original values are snapshotted and
restored on disconnect, uninstall, or daemon restart.

## Repository layout

| Path | Purpose |
|---|---|
| `cmd/cablenet/` | Host CLI |
| `pkg/usbmux/` | Pure-Go usbmuxd client, hotplug watcher, pair records |
| `pkg/installer/` | USB SSH / AFC2 / ramdisk installer and embedded deb |
| `pkg/dnsproxy/` | Optional AAAA-suppressing DNS forwarder |
| `internal/adblock/` | Curated tracker/ad hostname list |
| `internal/app/` | Shared USB session/proxy lifecycle |
| `internal/ui/` | Inline renderer, spinner, raw key reader |
| `internal/mux/` | Stream multiplexer over one USB TCP connection |
| `internal/proxy/` | HTTP CONNECT, SOCKS5, TLS MITM, Brotli/Zstd, WebP/AVIF transcoding |
| `device/src/cablenetd.c` | Daemon core: streams, USB session, control, deb install |
| `device/src/cablenetd_net.c` | Listeners, direct proxy fallback, DNS responder |
| `device/src/cablenetd.h` | Shared C types/globals |
| `device/src/CableNetSystemProxy.c` | configd network/proxy state + restore |
| `device/src/CableNetTweak.m` | Optional MobileSubstrate fallback hooks |
| `device/packaging/CableNet.plist` | MobileSubstrate filter |
| `device/packaging/com.n4vxn.cablenetd.plist` | LaunchDaemon |
| `scripts/build_device.sh` | Fat armv6 + armv7 build using the 3.1.3 SDK |
| `scripts/package_deb.sh` | Reversible `.deb` packaging |
| `tools/` | On-device diagnostic helpers (`cn-url`, `cn-reach`, `cn-ds`) |

## Interactive mode

Run the binary with no arguments in a terminal:

```sh
./build/cablenet
```

It polls USB, waits for an iPod/iPhone, offers a numbered picker when several
USB devices are attached, and offers to install the embedded `.deb` if
`cablenetd` is not running. After setup it drops into a normal-terminal live
dashboard (no alternate screen, scrollback preserved):

```text
Tabs: **Main | Doctor | Traffic | Devices**
- `tab` / `←` / `→` switch tabs
- `↑` / `↓` select actions
- `enter` activate
- `r` rerun doctor
- `q` / `ctrl+c` cleanly stop and restore configd state

Main cards show USB/ports, live rates, streams, and blocked count. Main also
contains the ad-blocker toggle plus clipboard, CA profile, and uninstall actions.
Doctor, Traffic, and Devices use scrollable viewports. Explicit commands
(`cablenet run`, `cablenet install`, `cablenet doctor`, `cablenet dns`) still
work for scripts.

## Quick start

### 1. Build the host

```sh
go build -o build/cablenet ./cmd/cablenet
```

### 2. Build and package the device side

Requires the iPhoneOS 3.1.3 SDK and `ldid`:

```sh
./scripts/build_device.sh
./scripts/package_deb.sh
```

Output:

```text
build/com.n4vxn.cablenet_1.0_iphoneos-arm.deb
```

### 3. Install over USB (no Wi-Fi SSH required)

```sh
./build/cablenet install
```

The host embeds the device `.deb` and installs it entirely over USB:

1. **USB SSH** (port 22): uploads the deb to `/tmp`, runs `dpkg -i`, loads the
   LaunchDaemon, and removes the temporary file.
2. **AFC2** (no OpenSSH required): writes the deb to
   `/var/root/Media/Cydia/AutoInstall/` and, with `--reboot --yes`, requests a
   reboot through diagnostics_relay. Some 3.x lockdownd builds require a
   session TLS mode that Go's TLS stack cannot negotiate; on those devices the
   installer reports the AFC2 error and falls back to SSH/ramdisk.
3. **SSH Ramdisk**: if port 22 points at a Legacy-iOS-Kit ramdisk, extracts
   `data.tar.gz` directly under `/mnt1` and sets modes/ownership without dpkg.

Useful flags:

```sh
./build/cablenet install --ssh-password alpine
./build/cablenet install --tier afc2 --reboot --yes
./build/cablenet install --tier ramdisk
```

The legacy `.deb` is also available at
`build/com.n4vxn.cablenet_1.0_iphoneos-arm.deb` if you prefer manual install:

```sh
scp build/com.n4vxn.cablenet_1.0_iphoneos-arm.deb root@<device>:/tmp/
ssh root@<device> "dpkg -i /tmp/com.n4vxn.cablenet_1.0_iphoneos-arm.deb"
```

### 4. Run the host

```sh
./build/cablenet run --tls-proxy
```

The host prints the CA profile URL. On the iPod, with the tunnel running, open:

```text
http://cablenet.test/ca.mobileconfig
```

Install the profile once in Safari. Then browse normally.

## CLI

```text
cablenet run        [--tls-proxy] [--device UDID] [--port 62080]
cablenet status
cablenet devices
cablenet ca export  [--dir DIR]
cablenet clipboard  [TEXT]
cablenet install    [--tier auto|ssh|afc2|ramdisk] [--ssh-password PW]
cablenet push-deb   FILE.deb [--push-only]
```

Useful flags:

- `--tls-proxy` — terminate modern TLS/HTTP2 and modernize content.
- `--no-rewrite` — terminate TLS but do not decompress/transcode.
- `--max-image N` — downscale images larger than N pixels.
- `--direct HOST:PORT` — bypass usbmuxd (testing / `iproxy`).
- `--no-reconnect` — exit when USB drops.

Raw mode (no TLS MITM):

```sh
./build/cablenet run
```

This passes TLS end-to-end and pairs with on-device TLS modernizers.

## Web modernizer

In `--tls-proxy` mode the host:

- terminates TLS 1.2/1.3 from the server using a local per-host CA;
- presents a TLS 1.0-compatible endpoint to iOS 3.1.3;
- negotiates HTTP/2 upstream;
- decodes gzip, deflate, Brotli, and Zstd;
- converts WebP and AVIF to JPEG/PNG;
- downscales oversized images;
- strips CSP/HSTS/COOP/COEP/Alt-Svc headers.

## Diagnostics

```sh
./build/cablenet doctor
```

Checks usbmuxd, USB transport, lockdownd/trust state, SSH, AFC2, the device
proxy port, and (optionally) the daemon control port. `--probe-daemon` opens
port 62080 and will preempt an active `cablenet run` session.

Optional DNS forwarder for legacy devices (AAAA stripped, A records cached,
optional sinkhole list):

```sh
./build/cablenet dns --listen 127.0.0.1:53 --upstream 1.1.1.1:53
```

## Hardening

- `cablenetd` raises `RLIMIT_NOFILE` to 4096 at startup.
- Stream table is capped at 256 concurrent streams.
- Host keepalive is 3 s; the daemon tears down configd state after a 10 s
  heartbeat silence or a closed USB socket.
- configd keys are re-asserted every few seconds while USB is alive.
- Startup recovery restores snapshotted configd keys after a crash or power
  loss.
- AFC2 and SSH uploads are cleaned up on success or failure.

## Troubleshooting: Safari says "cannot connect to server"

iOS 3.1.3 Safari caches proxy/reachability state per process. If Safari was
already open before the tunnel came up, it can keep using stale state even
though CableNet is healthy. Fix it without respringing:

```sh
cablenet fix-safari
```

or use **Main → Fix Safari connection (restart Safari)** in the TUI. Then open
Safari again. Start the CLI before Safari when possible.

## Notes and limitations

- The iPod must be jailbroken for `cablenetd` and the LaunchDaemon.
- Modern SPA/JavaScript-heavy sites will not fully render on iOS 3.1.3 WebKit.
  A future "Lite/Reader" mode is the practical fix.
- Certificate-pinned apps will reject the MITM CA; use raw mode for those.
- The default Cydia sources include dead 2009 repositories. Remove ModMyI,
  ZodTTD, and ultrasn0w for clean refresh output.
- The local CA private key remains on the host at `~/.cablenet/`. Never commit
  or share it.

## Uninstall

```sh
dpkg -r com.n4vxn.cablenet
```

The package restores configd values, unloads the daemon, and removes its state.

## Security

CableNet's TLS proxy performs local MITM by design. It is intended only for
your own devices on your own cable. Do not expose the proxy or CA key to a
network or other users.

## License

License TBD.
