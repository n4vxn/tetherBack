# Development

## Layout

```text
cmd/tetherback/        Cobra CLI and TUI entry
internal/app/          shared USB session/proxy lifecycle
internal/config/       persisted user settings
internal/history/      persisted session summaries
internal/hostlog/      capped host diagnostics
internal/report/       sanitized Markdown report renderer
internal/mux/          stream multiplexer
internal/proxy/        HTTP/SOCKS/TLS proxy and rewrite pipeline
internal/tui/          Bubble Tea dashboard
internal/ui/           setup-time terminal helpers
internal/dnsproxy/     DNS forwarder
internal/adblock/      tracker/ad hostname list
pkg/usbmux/            pure-Go usbmuxd client
pkg/installer/         USB SSH installer, target check, embedded deb
device/src/            daemon, configd bridge, optional tweak
device/packaging/      LaunchDaemon and MobileSubstrate plists
tools/                 on-device diagnostics
scripts/               host/device build and packaging
docs/                  this documentation
```

## Build and test

```sh
go test ./...
go build -o build/tetherback ./cmd/tetherback
./scripts/build_device.sh
./scripts/package_deb.sh
```

Device builds require the iPhoneOS 3.1.3 SDK. Set `TETHERBACK_SDK` or
`IPC_SDK` if it is not found automatically.

## Adding a device

1. Add the USB product ID to `pkg/usbmux/device.go` for a friendly name.
2. Verify the device passes `installer.TargetInfo.ValidateTarget` (32-bit iOS
   3.1 through 9.3.6; reject 10+, arm64, and unsupported subtypes).
3. Add the model to `docs/compatibility.md` as untested.
4. Run the hardware checklist in that document before marking it tested.

## Adding a proxy transform

- Implement the rewrite in `internal/proxy`.
- Keep raw mode byte-preserving.
- Add tests to `internal/proxy`; integration tests are gated behind
  `TETHERBACK_E2E=1`.

## Persistent state

New user-visible settings belong in `internal/config`. Sessions are recorded
through `internal/history`. Both use atomic writes under `~/.tetherback/` and
must remain safe when the file is missing or corrupt. Keep the TUI toggle and
the equivalent CLI flag in sync.

## Device state changes

Any new configd key must be:

- added to `managed_keys()`,
- snapshotted before modification,
- removed or restored in `cleanup_ours()`/`cn_system_proxy_restore()`,
- safe when the host disappears.

See `device/src/TetherBackSystemProxy.c`.
