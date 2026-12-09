# Troubleshooting

## The host is not running

The device proxy points at `127.0.0.1:8080` only while the host session is
alive. Keep `tetherback` running, and do not quit the TUI while the device is
using the network.

After the host exits, `tetherbackd` restores configd state. Apps may show
connection errors until the host is started again.

## Safari/cache issues

A long-running browser can cache stale proxy/reachability state. If the tunnel
is healthy (`tetherback doctor` and a fresh HTTP request work) but the browser
shows an old error:

- close and reopen the browser,
- or respring the device.

Start the host before opening the browser when possible.

## “Cannot connect to server”

Check:

```sh
tetherback doctor
scutil --proxy
```

On the device, `State:/Network/Global/Proxies` and
`State:/Network/Service/TetherBack/Proxies` should point to `127.0.0.1:8080`.
A missing proxy key usually means the host is not connected.

## Wi-Fi-required apps

Some apps require a Wi-Fi association. TetherBack publishes a Wi-Fi-like
association while the tunnel is active and injects into `itunesstored` for
App Store networking. This path is **experimental**; App Store behavior has not
been verified on the tested 3.1.3 device.

## AFC2 fails

AFC2 depends on lockdownd session TLS and is not reliable on all firmware. Use
USB SSH:

```sh
tetherback install --tier ssh --ssh-password <root-password>
```

If SSH is not installed, install OpenSSH through the device's package manager.

## Lockdownd preflight warning

The installer may warn that lockdownd did not return `ProductType`. It falls
back to USB SSH. This is expected on some older firmware and is non-fatal.

## Cydia refresh errors

Cydia's stock source list contains old repositories that no longer exist
(ModMyI, ZodTTD, ultrasn0w). Remove those sources in Cydia. TetherBack is not
the cause of those refresh failures.

## Device unplugged while running

Leave the CLI open and plug the device back in. The host retries every couple
of seconds and reconnects automatically. The History tab records the dropped
session and the new one. Use `tetherback run --no-reconnect` if you want the
command to exit on the first disconnect instead.

## Settings or history look wrong

Settings are in `~/.tetherback/config.json` and session history is in
`~/.tetherback/history.json`. Both are created on first use. Delete either file
to reset it; a corrupt file is backed up as `.bak` and replaced with defaults.
`tetherback config` shows the current settings, and `tetherback history` prints
the session log. Command flags override saved settings for that run.

## Device state left behind

On an unclean host kill, the daemon's watchdog restores state within a few
seconds. If needed, reconnect the host or run the package's `prerm`/uninstall
path:

```sh
ssh root@<device> "dpkg -r com.n4vxn.tetherback"
```
