#!/bin/bash
# Build the reversible CableNet .deb from build/device artifacts.
set -euo pipefail
cd "$(dirname "$0")/.."

[ -x build/device/cablenetd ] || { echo "run scripts/build_device.sh first" >&2; exit 1; }
[ -f build/device/CableNet.dylib ] || { echo "run scripts/build_device.sh first" >&2; exit 1; }

PKG="com.n4vxn.cablenet"
VERSION="1.0"
ROOT="build/deb-root"
WORK="build/deb"
DEB="build/${PKG}_${VERSION}_iphoneos-arm.deb"
rm -rf "$ROOT" "$WORK" "$DEB"
mkdir -p "$ROOT/usr/bin" \
         "$ROOT/Library/MobileSubstrate/DynamicLibraries" \
         "$ROOT/Library/LaunchDaemons" \
         "$ROOT/Library/CableNet" \
         "$ROOT/var/mobile/Library/Preferences" \
         "$WORK"

install -m 0755 build/device/cablenetd "$ROOT/usr/bin/cablenetd"
install -m 0755 build/device/CableNet.dylib "$ROOT/Library/MobileSubstrate/DynamicLibraries/CableNet.dylib"
install -m 0755 build/device/cn-open "$ROOT/usr/bin/cn-open"
install -m 0644 build/device/CableNet.plist "$ROOT/Library/MobileSubstrate/DynamicLibraries/CableNet.plist"
install -m 0644 build/device/com.n4vxn.cablenetd.plist "$ROOT/Library/LaunchDaemons/com.n4vxn.cablenetd.plist"
install -m 0644 build/device/com.n4vxn.cablenet.plist "$ROOT/var/mobile/Library/Preferences/com.n4vxn.cablenet.plist"

cat > "$ROOT/Library/CableNet/README.txt" <<'EOF'
CableNet is installed.

Start the host on your Mac:   cablenet run --tls-proxy
Then, on the iPod, install the CableNet root CA once by opening:
    http://cablenet.test/ca.mobileconfig
in Safari (the host proxy serves it) and installing the profile.

The daemon starts at boot. The tweak activates only while the host USB
tunnel is alive; when unplugged, reachability and proxy settings revert.

Uninstall:  dpkg -r com.n4vxn.cablenet
EOF
chmod 0644 "$ROOT/Library/CableNet/README.txt"

cat > "$WORK/control" <<EOF
Package: $PKG
Name: CableNet
Version: $VERSION
Architecture: iphoneos-arm
Description: USB reverse-tethering and web modernizer for iPod touch 1G / iPhone OS 3.1.3.
Maintainer: n4vxn
Author: n4vxn
Section: Tweaks
Depends: mobilesubstrate, firmware (>= 3.1)
Installed-Size: $(du -sk "$ROOT" | awk '{print $1}')
EOF

cat > "$WORK/postinst" <<'EOF'
#!/bin/sh
set -e
mkdir -p /var/mobile/Media/CableNet
chown mobile:mobile /var/mobile/Media/CableNet 2>/dev/null || true
chmod 0755 /var/mobile/Media/CableNet 2>/dev/null || true
chmod 0755 /usr/bin/cablenetd 2>/dev/null || true
chmod 0755 /Library/MobileSubstrate/DynamicLibraries/CableNet.dylib 2>/dev/null || true
chmod 0644 /Library/MobileSubstrate/DynamicLibraries/CableNet.plist 2>/dev/null || true
chmod 0644 /Library/LaunchDaemons/com.n4vxn.cablenetd.plist 2>/dev/null || true

# apt7-lib on 3.1.3 gets its proxy from configd (cablenetd writes it), but
# apt7-ssl / libcurl methods still honor apt.conf.d.
mkdir -p /etc/apt/apt.conf.d 2>/dev/null || true
cat > /etc/apt/apt.conf.d/99cablenet <<'APT'
Acquire::http::Proxy "http://127.0.0.1:8080";
Acquire::https::Proxy "http://127.0.0.1:8080";
Acquire::http::Timeout "30";
Acquire::https::Timeout "30";
APT
chmod 0644 /etc/apt/apt.conf.d/99cablenet 2>/dev/null || true

if command -v launchctl >/dev/null 2>&1; then
  launchctl unload -w /Library/LaunchDaemons/com.n4vxn.cablenetd.plist >/dev/null 2>&1 || true
  launchctl load   -w /Library/LaunchDaemons/com.n4vxn.cablenetd.plist >/dev/null 2>&1 || true
fi

echo "CableNet installed."
echo "Start the host with: cablenet run --tls-proxy"
echo "Respringing to load the tweak..."
killall SpringBoard >/dev/null 2>&1 || true
exit 0
EOF
chmod 0755 "$WORK/postinst"

cat > "$WORK/prerm" <<'EOF'
#!/bin/sh
[ "$1" = "upgrade" ] && exit 0
if command -v launchctl >/dev/null 2>&1; then
  launchctl unload -w /Library/LaunchDaemons/com.n4vxn.cablenetd.plist >/dev/null 2>&1 || true
fi
killall cablenetd >/dev/null 2>&1 || true
sleep 1
/usr/bin/cablenetd --restore >/dev/null 2>&1 || true
rm -f /etc/apt/apt.conf.d/99cablenet
rm -f /var/mobile/Media/CableNet/active
rm -f /var/mobile/Media/CableNet/action
exit 0
EOF
chmod 0755 "$WORK/prerm"

cat > "$WORK/postrm" <<'EOF'
#!/bin/sh
[ "$1" = "upgrade" ] && exit 0
rm -f /etc/apt/apt.conf.d/99cablenet
rm -rf /var/mobile/Media/CableNet
rm -f /etc/ssl/certs/cablenet-ca.crt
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
