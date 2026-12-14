# Architecture

TetherBack has two halves:

- **Host (`tetherback`)** - Go binary: USB discovery, stream multiplexing,
  HTTP/SOCKS proxying, TLS termination, content transformation, diagnostics.
- **Device (`tetherbackd`)** - C daemon plus optional MobileSubstrate tweak:
  configd state, local proxy listeners, DNS responder, companion actions.

```text
App / Safari / Cydia
        │ configd proxy / reachability
        ▼
   tetherbackd (device) :8080 HTTP, :1080 SOCKS, :53 DNS, :62080 USB
        │ usbmuxd / USB
        ▼
   tetherback (host)
        │
        ├── TLS 1.2/1.3 + HTTP/2 upstream
        ├── Brotli / Zstd / gzip decoding
        ├── WebP / AVIF → JPEG/PNG
        └── ad/tracker blocking
        ▼
     the internet
```

## Host packages

| Path | Responsibility |
|---|---|
| `cmd/tetherback` | Cobra commands, TUI, setup flow |
| `pkg/usbmux` | Pure-Go usbmuxd client, device list, hotplug |
| `internal/mux` | Framed stream multiplexer over one USB TCP stream |
| `internal/proxy` | HTTP/CONNECT, SOCKS5, TLS proxy, rewrite pipeline, image pipeline |
| `internal/app` | Shared session/proxy lifecycle used by CLI and TUI |
| `internal/config` | Persisted user settings |
| `internal/history` | Persisted per-session summaries |
| `internal/hostlog` | Capped host diagnostics |
| `internal/report` | Sanitized Markdown report renderer |
| `internal/tui` | Bubble Tea dashboard |
| `internal/ui` | USB wait spinner and terminal checks |
| `internal/dnsproxy` | Optional DNS forwarder with AAAA suppression |
| `internal/adblock` | Curated tracker/ad hostname list |
| `pkg/installer` | USB SSH install, target check, embedded package |

## Device components

| Path | Responsibility |
|---|---|
| `device/src/tetherbackd.c` | streams, USB session, control, clipboard/deb |
| `device/src/tetherbackd_net.c` | listeners, direct proxy fallback, DNS |
| `device/src/tetherbackd.h` | shared C declarations |
| `device/src/TetherBackSystemProxy.c` | configd keys, snapshot/restore |
| `device/src/TetherBackTweak.m` | optional reachability/proxy/Wi-Fi fallback hooks |
| `device/packaging/*.plist` | LaunchDaemon and MobileSubstrate filter |

## Device network state

While the host tunnel is alive, `tetherbackd` publishes:

```text
State:/Network/Global/IPv4
State:/Network/Global/DNS
State:/Network/Global/Proxies
State:/Network/Service/TetherBack/IPv4
State:/Network/Service/TetherBack/Interface
State:/Network/Service/TetherBack/DNS
State:/Network/Service/TetherBack/Proxies
State:/Network/Interface/lo0/IPv4
State:/Network/Interface/lo0/Link
```

The original values are snapshotted before modification. They are restored on:

- clean host exit (SIGTERM/SIGINT or TUI quit),
- USB socket close,
- heartbeat timeout,
- daemon startup after an unclean shutdown,
- package uninstall.

A watchdog re-asserts the keys if configd rewrites them while the host is
connected.

## Raw TCP, DNS, and CA trust

`TetherBack.dylib` hooks `connect()` and `getaddrinfo()` in every process except
a small daemon denylist. Non-loopback, non-private, non-UDP IPv4 connections
are redirected to the device's local SOCKS5 listener (`:1080`). The SOCKS
request carries the hostname when the hook saw a matching `getaddrinfo`, or the
IP otherwise. The host relays plain protocols and terminates/re-encrypts TLS,
so legacy clients get modern TLS and a certificate from the local CA.

The device DNS listener (`:53`) forwards each query over a `ModeDNS` mux stream
to the host `dnsproxy` instead of synthesizing `127.0.0.1`. The old synthetic
reply remains as a fallback when no host is connected.

On every tunnel session the host sends the CA over a CONTROL frame. The daemon
writes `/etc/ssl/certs/tetherback-ca.crt`, rebuilds marked blocks in the system
bundle, and `postrm` removes them on uninstall.

## Proxying

`tetherbackd` accepts local HTTP and SOCKS5 connections and opens a stream to
the host over the mux. The host runs the actual proxy protocol.

- **Raw mode**: CONNECT and SOCKS5 are piped end-to-end, preserving TLS.
- **TLS mode**: the host terminates TLS with a local CA, fetches upstream over
  TLS 1.2/1.3 and HTTP/2, then rewrites the response for legacy WebKit.

## Installer

The host binary embeds the device package. `tetherback install` probes the
device and tries:

**USB SSH** - validates the target over the same connection, uploads
`/tmp/*.deb`, runs `dpkg -i`, and loads the daemon.

AFC2 is not used: iOS 3-9 lockdownd requires legacy TLS renegotiation, which
the Go host does not implement. A stock device, or a jailbroken device without
OpenSSH, cannot be installed this way.

## Diagnostics and reports

The host writes a capped `~/.tetherback/tetherback.log` for command lifecycle,
USB connects/disconnects, handshake failures, installer output, and proxy/TLS
errors. `tetherback doctor --report` combines that log with a device profile and
device log tails collected over USB SSH, then renders a Markdown report.
`internal/report` redacts visited URLs, masks local usernames, truncates UDIDs,
and never includes an SSH password. The TUI exposes the same report from its
Doctor tab.

## Lifecycle

The host is foreground-only. Closing the CLI, `q`, or `Ctrl+C` ends the mux
session. The daemon then restores configd state so the device no longer has a
fake proxy or online state.

`internal/app` keeps retrying while the host is open. If the device is
unplugged, the session is recorded, its state is cleared, and the next attached
device with the same UDID is picked up automatically. The dashboard shows the
reconnecting state and refreshes its device checks against the live usbmux ID.

## iOS 7-9 notes

The iOS 9.3.6 iPhone 4S root filesystem was inspected to keep one code path
across the supported range:

- `SystemConfiguration` still exports `SCNetworkReachabilityGetFlags`,
  `SCDynamicStoreCopyProxies`, and `SCDynamicStoreCopyValue`.
- `CFNetwork` still exports `CFNetworkCopySystemProxySettings`,
  `CFNetworkCopyProxiesForURL`, and `CFNetworkCopyProxiesForAutoConfigurationScript`.
  On 9.3.6 the private `__SCNetworkReachabilityGetFlags` is absent and
  `__CFNetworkCopySystemProxySettings` is non-exported, so only the public
  symbols are dlsym-able. Internal CFNetwork callers still read configd state.
- `CaptiveNetwork` moved from `System/Library/Frameworks` to
  `System/Library/PrivateFrameworks`. Its 9.3.6 exports are the
  double-underscore `__CNCopySupportedInterfaces` and
  `__CNCopyCurrentNetworkInfo`; the tweak retries plain, single-underscore,
  and double-underscore names.
- SpringBoard's `SBWiFiManager` uses `wiFiEnabled`, `isAssociated`, `isPowered`,
  `currentNetworkName`, and `signalStrengthBars` on iOS 7-9. The tweak swizzles
  both these and the older iPhone OS 3 names.
- `nsurlsessiond` and `mDNSResponder` consume configd state directly. They do
  not call the public proxy copy functions, so configd is the proxy integration
  point. `/usr/libexec/nsurlsessiond` is also in the MobileSubstrate filter so
  its reachability path can be covered.
- Safari's networking runs in `com.apple.WebKit.Networking`, and App Store
  networking runs in `itunesstored` under
  `System/Library/PrivateFrameworks/iTunesStore.framework/Support`. Both are
  included in the MobileSubstrate filter.
- The active-tunnel flag is published with Darwin notify
  (`com.n4vxn.tetherback.active`) because iOS 7+ app containers cannot reliably
  read `/var/mobile/Media/TetherBack/active`. The tweak also checks
  `State:/Network/Global/Proxies` through configd, then falls back to the file
  for older releases.

This is static evidence from the IPSW. A live 9.3.6 device is still required to
prove Configd accepts the state on a cellular device, that amfid accepts the
signed dylib, and that App Store honors the presentation.

## Settings and history

Host preferences live in `~/.tetherback/config.json`:

- ad/tracker blocking
- content rewriting
- maximum image dimension
- last device UDID and model
- last TLS proxy mode

The TUI writes these values when a toggle changes. `tetherback run` updates the
same file and uses it as defaults when a flag is not passed, so a flag always
wins for that run.

Each connected session appends an entry to `~/.tetherback/history.json` with
the device, start and end time, duration, bytes up/down, blocked count, and the
reason it ended. The History tab reads this file, so sessions survive restarts.
Files are written atomically with mode `0600`.
