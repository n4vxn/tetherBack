#!/bin/bash
# Build the reversible TetherBack .deb from build/device artifacts.
set -euo pipefail
cd "$(dirname "$0")/.."

[ -x build/device/tetherbackd ] || { echo "run scripts/build_device.sh first" >&2; exit 1; }
[ -f build/device/TetherBack.dylib ] || { echo "run scripts/build_device.sh first" >&2; exit 1; }

PKG="com.n4vxn.tetherback"
VERSION="1.0"
ROOT="build/deb-root"
WORK="build/deb"
DEB="build/${PKG}_${VERSION}_iphoneos-arm.deb"
rm -rf "$ROOT" "$WORK" "$DEB"
mkdir -p "$ROOT/usr/bin" \
         "$ROOT/Library/MobileSubstrate/DynamicLibraries" \
         "$ROOT/Library/LaunchDaemons" \
         "$ROOT/Library/TetherBack" \
         "$ROOT/var/mobile/Library/Preferences" \
         "$WORK"

install -m 0755 build/device/tetherbackd "$ROOT/usr/bin/tetherbackd"
install -m 0755 build/device/TetherBack.dylib "$ROOT/Library/MobileSubstrate/DynamicLibraries/TetherBack.dylib"
install -m 0644 build/device/TetherBack.plist "$ROOT/Library/MobileSubstrate/DynamicLibraries/TetherBack.plist"
install -m 0644 build/device/com.n4vxn.tetherbackd.plist "$ROOT/Library/LaunchDaemons/com.n4vxn.tetherbackd.plist"
install -m 0644 build/device/com.n4vxn.tetherback.plist "$ROOT/var/mobile/Library/Preferences/com.n4vxn.tetherback.plist"

cat > "$ROOT/Library/TetherBack/README.txt" <<'EOF'
TetherBack is installed.

Start the host on your computer:   tetherback run --tls-proxy
Then, on the device, install the TetherBack root CA once by opening:
    http://tetherback.test/ca.mobileconfig
in Safari (the host proxy serves it) and installing the profile.

The daemon starts at boot. The tweak activates only while the host USB
tunnel is alive; when unplugged, reachability and proxy settings revert.
While connected, DNS and raw TCP are forwarded over USB, and the host CA is
installed into /etc/ssl/certs for terminal curl, apt, and git. Uninstall
removes the CA and its bundle entries.

Uninstall:  dpkg -r com.n4vxn.tetherback
EOF
chmod 0644 "$ROOT/Library/TetherBack/README.txt"

cat > "$WORK/control" <<EOF
Package: $PKG
Name: TetherBack
Version: $VERSION
Architecture: iphoneos-arm
Description: USB reverse-tethering and web modernizer for legacy 32-bit iOS devices.
Maintainer: n4vxn
Author: n4vxn
Section: Tweaks
Depends: mobilesubstrate | com.ex.substitute, firmware (>= 3.1), firmware (<< 10.0)
Installed-Size: $(du -sk "$ROOT" | awk '{print $1}')
EOF

cat > "$WORK/postinst" <<'EOF'
#!/bin/sh
set -e
mkdir -p /var/mobile/Media/TetherBack
chown mobile:mobile /var/mobile/Media/TetherBack 2>/dev/null || true
chmod 0755 /var/mobile/Media/TetherBack 2>/dev/null || true
chmod 0755 /usr/bin/tetherbackd 2>/dev/null || true
chmod 0755 /Library/MobileSubstrate/DynamicLibraries/TetherBack.dylib 2>/dev/null || true
chmod 0644 /Library/MobileSubstrate/DynamicLibraries/TetherBack.plist 2>/dev/null || true
chmod 0644 /Library/LaunchDaemons/com.n4vxn.tetherbackd.plist 2>/dev/null || true

# apt7-lib on 3.1.3 gets its proxy from configd (tetherbackd writes it), but
# apt7-ssl / libcurl methods still honor apt.conf.d.
mkdir -p /etc/apt/apt.conf.d 2>/dev/null || true
cat > /etc/apt/apt.conf.d/99tetherback <<'APT'
Acquire::http::Proxy "http://127.0.0.1:8080";
Acquire::https::Proxy "http://127.0.0.1:8080";
Acquire::http::Timeout "30";
Acquire::https::Timeout "30";
APT
chmod 0644 /etc/apt/apt.conf.d/99tetherback 2>/dev/null || true

if command -v launchctl >/dev/null 2>&1; then
  launchctl unload -w /Library/LaunchDaemons/com.n4vxn.tetherbackd.plist >/dev/null 2>&1 || true
  launchctl load   -w /Library/LaunchDaemons/com.n4vxn.tetherbackd.plist >/dev/null 2>&1 || true
fi

echo "TetherBack installed."
echo "Start the host with: tetherback run --tls-proxy"
echo "Respringing to load the tweak..."
killall SpringBoard >/dev/null 2>&1 || true
exit 0
EOF
chmod 0755 "$WORK/postinst"

cat > "$WORK/prerm" <<'EOF'
#!/bin/sh
[ "$1" = "upgrade" ] && exit 0
if command -v launchctl >/dev/null 2>&1; then
  launchctl unload -w /Library/LaunchDaemons/com.n4vxn.tetherbackd.plist >/dev/null 2>&1 || true
fi
killall tetherbackd >/dev/null 2>&1 || true
sleep 1
/usr/bin/tetherbackd --restore >/dev/null 2>&1 || true
rm -f /etc/apt/apt.conf.d/99tetherback
rm -f /var/mobile/Media/TetherBack/active
rm -f /var/mobile/Media/TetherBack/action
exit 0
EOF
chmod 0755 "$WORK/prerm"

cat > "$WORK/postrm" <<'EOF'
#!/bin/sh
[ "$1" = "upgrade" ] && exit 0
rm -f /etc/apt/apt.conf.d/99tetherback
rm -rf /var/mobile/Media/TetherBack
rm -f /etc/ssl/certs/tetherback-ca.crt
for f in /etc/ssl/certs/ca-certificates.crt /usr/lib/ssl/certs/ca-certificates.crt /etc/ssl/cert.pem /usr/local/etc/openssl/cert.pem; do
  [ -f "$f" ] || continue
  awk '/^# TetherBack CA begin$/{skip=1;next} /^# TetherBack CA end$/{skip=0;next} !skip{print}' "$f" > "$f.tetherback.tmp" 2>/dev/null && mv "$f.tetherback.tmp" "$f"
  [ -s "$f" ] || rm -f "$f"
done
killall SpringBoard >/dev/null 2>&1 || true
exit 0
EOF
chmod 0755 "$WORK/postrm"

echo 2.0 > "$WORK/debian-binary"
COPYFILE_DISABLE=1 tar --no-xattrs --uid 0 --gid 0 --uname root --gname wheel \
  -czf "$WORK/control.tar.gz" -C "$WORK" control postinst prerm postrm
COPYFILE_DISABLE=1 tar --no-xattrs --uid 0 --gid 0 --uname root --gname wheel \
  -czf "$WORK/data.tar.gz" -C "$ROOT" .
( cd "$WORK" && ar rc "$OLDPWD/$DEB" debian-binary control.tar.gz data.tar.gz )
# Verify the payload is gzip (iOS 3.1.3 dpkg cannot handle xz/zstd).
COPYFILE_DISABLE=1 tar -tzf "$WORK/data.tar.gz" >/dev/null

echo "built $DEB"
mkdir -p pkg/installer/assets
cp "$DEB" pkg/installer/assets/
ar t "$DEB"
