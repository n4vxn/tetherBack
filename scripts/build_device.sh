#!/bin/bash
# Build cablenetd and CableNet.dylib for iPhone OS 3.1.3 (fat armv6 + armv7).
set -euo pipefail
cd "$(dirname "$0")/.."

find_sdk() {
  local candidates=(
    "${CABLENET_SDK:-}"
    "${IPC_SDK:-}"
    "work/sdk/iPhoneOS3.1.3.sdk"
    "../ipod-exp/work/sdk/iPhoneOS3.1.3.sdk"
    "$HOME/Documents/programming/ipod-exp/work/sdk/iPhoneOS3.1.3.sdk"
  )
  for c in "${candidates[@]}"; do
    [ -n "$c" ] && [ -d "$c/System/Library/Frameworks/UIKit.framework" ] && { echo "$c"; return 0; }
  done
  return 1
}

SDK="$(find_sdk)" || {
  echo "error: iPhoneOS 3.1.3 SDK not found; set CABLENET_SDK" >&2
  exit 1
}
ARCHS="${CABLENET_ARCHS:-armv6 armv7}"
OUT="build/device"
OBJ="$OUT/obj"
rm -rf "$OBJ" "$OUT"
mkdir -p "$OBJ"

COMMON_CFLAGS=(-isysroot "$SDK" -miphoneos-version-min=3.1.3 -O2 -Wall -Wextra
  -Wno-unused-parameter -Wno-deprecated-declarations)

echo "== SDK: $SDK"
echo "== archs: $ARCHS"

DAEMON_SLICES=()
TWEAK_SLICES=()
CNOPEN_SLICES=()
for ARCH in $ARCHS; do
  echo "== compiling $ARCH"
  TARGET="$ARCH-apple-darwin9"
  clang -target "$TARGET" "${COMMON_CFLAGS[@]}" -std=gnu99 -pthread \
    device/src/cablenetd.c device/src/cablenetd_net.c device/src/CableNetSystemProxy.c \
    -o "$OBJ/cablenetd-$ARCH" \
    -framework CoreFoundation -framework SystemConfiguration -lSystem

  clang -target "$TARGET" "${COMMON_CFLAGS[@]}" -fno-objc-arc -fobjc-runtime=macosx-10.5 \
    -dynamiclib -install_name /Library/MobileSubstrate/DynamicLibraries/CableNet.dylib \
    -Wl,-undefined,dynamic_lookup \
    device/src/CableNetTweak.m \
    -o "$OBJ/CableNet-$ARCH.dylib" \
    -framework Foundation -framework UIKit -framework SystemConfiguration \
    -framework CFNetwork -lSystem

  clang -target "$TARGET" "${COMMON_CFLAGS[@]}" -fno-objc-arc -fobjc-runtime=macosx-10.5 \
    tools/cn-open.m -o "$OBJ/cn-open-$ARCH" \
    -framework Foundation -lSystem

  DAEMON_SLICES+=("$OBJ/cablenetd-$ARCH")
  TWEAK_SLICES+=("$OBJ/CableNet-$ARCH.dylib")
  CNOPEN_SLICES+=("$OBJ/cn-open-$ARCH")
done

lipo -create "${DAEMON_SLICES[@]}" -output "$OUT/cablenetd"
lipo -create "${TWEAK_SLICES[@]}" -output "$OUT/CableNet.dylib"
lipo -create "${CNOPEN_SLICES[@]}" -output "$OUT/cn-open"

if command -v ldid >/dev/null 2>&1; then
  echo "== signing"
  ldid -S "$OUT/cablenetd" || true
  ldid -S "$OUT/CableNet.dylib" || true
  ldid -S "$OUT/cn-open" || true
else
  echo "note: ldid not found; binaries are unsigned" >&2
fi

cp device/packaging/CableNet.plist "$OUT/CableNet.plist"
cp device/packaging/com.n4vxn.cablenetd.plist "$OUT/com.n4vxn.cablenetd.plist"
cp device/packaging/com.n4vxn.cablenet.plist "$OUT/com.n4vxn.cablenet.plist"

echo "== built"
file "$OUT/cablenetd" "$OUT/CableNet.dylib" "$OUT/cn-open"
lipo -info "$OUT/cablenetd"
lipo -info "$OUT/CableNet.dylib"
otool -L "$OUT/cablenetd"
