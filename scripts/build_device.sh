#!/bin/bash
# Build tetherbackd and TetherBack.dylib with the iPhoneOS 3.1.3 SDK.
# Targets 32-bit iOS 3.1-9.3.6 with a fat armv6 + armv7 Mach-O.
set -euo pipefail
cd "$(dirname "$0")/.."

find_sdk() {
  local candidates=(
    "${TETHERBACK_SDK:-}"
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
  echo "error: iPhoneOS 3.1.3 SDK not found; set TETHERBACK_SDK" >&2
  exit 1
}
ARCHS="${TETHERBACK_ARCHS:-armv6 armv7}"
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
for ARCH in $ARCHS; do
  echo "== compiling $ARCH"
  TARGET="$ARCH-apple-darwin9"
  clang -target "$TARGET" "${COMMON_CFLAGS[@]}" -std=gnu99 -pthread \
    device/src/tetherbackd.c device/src/tetherbackd_net.c device/src/TetherBackSystemProxy.c \
    -o "$OBJ/tetherbackd-$ARCH" \
    -framework CoreFoundation -framework SystemConfiguration -lSystem

  clang -target "$TARGET" "${COMMON_CFLAGS[@]}" -fno-objc-arc -fobjc-runtime=macosx-10.5 \
    -dynamiclib -install_name /Library/MobileSubstrate/DynamicLibraries/TetherBack.dylib \
    -Wl,-undefined,dynamic_lookup \
    device/src/TetherBackTweak.m \
    -o "$OBJ/TetherBack-$ARCH.dylib" \
    -framework Foundation -framework SystemConfiguration \
    -framework CFNetwork -lSystem

  DAEMON_SLICES+=("$OBJ/tetherbackd-$ARCH")
  TWEAK_SLICES+=("$OBJ/TetherBack-$ARCH.dylib")
done

lipo -create "${DAEMON_SLICES[@]}" -output "$OUT/tetherbackd"
lipo -create "${TWEAK_SLICES[@]}" -output "$OUT/TetherBack.dylib"

if command -v ldid >/dev/null 2>&1; then
  echo "== signing"
  ldid -S "$OUT/tetherbackd" || true
  ldid -S "$OUT/TetherBack.dylib" || true
else
  echo "note: ldid not found; binaries are unsigned" >&2
fi

cp device/packaging/TetherBack.plist "$OUT/TetherBack.plist"
cp device/packaging/com.n4vxn.tetherbackd.plist "$OUT/com.n4vxn.tetherbackd.plist"
cp device/packaging/com.n4vxn.tetherback.plist "$OUT/com.n4vxn.tetherback.plist"

echo "== built"
file "$OUT/tetherbackd" "$OUT/TetherBack.dylib"
lipo -info "$OUT/tetherbackd"
lipo -info "$OUT/TetherBack.dylib"
otool -L "$OUT/tetherbackd"
