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

## iOS 9.3.6 notes

On cellular models (`iPhone 4S`, cellular `iPad 2/3`, cellular `iPad mini 1`),
turn Cellular Data off while tethering. `configd` can otherwise prefer
`pdp_ip0` and change the primary network while TetherBack is publishing `lo0`.

If App Store or another app still reports that Wi-Fi is required, respring once
after installing and check `/var/mobile/Media/TetherBack/tweak.log` from
SpringBoard. On iOS 7-9, TetherBack uses a Darwin notify state rather than the
active file because app containers cannot read `/var/mobile/Media/TetherBack`.

## Wi-Fi-required apps

Some apps require a Wi-Fi association. TetherBack publishes a Wi-Fi-like
association while the tunnel is active and injects into `itunesstored` for
App Store networking. This path is **experimental**; App Store behavior has not
been verified on the tested 3.1.3 device.

## OpenSSH is missing or port 22 is closed

TetherBack installs and bootstraps over USB SSH on port 22. If the installer
reports that USB SSH is unavailable, OpenSSH is not installed or is not
listening.

If the device has working Wi-Fi, install OpenSSH from Cydia first.

If there is no working Wi-Fi, boot an SSH Ramdisk with
[Legacy iOS Kit](https://github.com/LukeZGD/Legacy-iOS-Kit) and install OpenSSH
from the ramdisk. You can also copy
`com.n4vxn.tetherback_1.0_iphoneos-arm.deb` to
`/mnt1/var/root/Media/Cydia/AutoInstall/` from the ramdisk so Cydia installs it
on the next boot. Then reboot into normal iOS and run:

```sh
tetherback install --tier ssh --ssh-password <root-password>
```

AFC2 is not an alternative install path on iOS 3-9 because lockdownd requires
legacy TLS renegotiation, which the Go host cannot perform.

## Collecting a bug report

Host diagnostics are in `~/.tetherback/tetherback.log` (capped at about
256 KB). Device diagnostics are in
`/var/mobile/Media/TetherBack/tetherbackd.log` and `tweak.log`.

Generate a Markdown report for a GitHub issue:

```sh
tetherback doctor --report
tetherback doctor --report --save
tetherback doctor --report --copy
```

`--save` writes `~/.tetherback/report.md`; `--copy` copies to the host
clipboard. In the TUI, open **Doctor** and press `c`.

The report pulls the device profile and device log tails over USB SSH when
available. If SSH is unavailable it still includes host/build details, settings,
doctor checks, and the host log tail. The SSH password is never stored in the
report. Visited URLs are redacted, local usernames are masked, and UDIDs are
truncated. Review the report before posting it.

For a report to be useful, keep the failing session running when possible and
note what you were doing (install, Safari, App Store, reconnect, and so on).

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
