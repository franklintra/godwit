#!/bin/bash
# Builds what the app links, on a Mac with Xcode:
#   build/engine/<sdk>/libgodwit.a and libgodwit.h   the Go engine (cmd/godwit-ios)
#   build/Sqlitecore/                                MyGo's SQLite module, a Swift package
# Usage: Tools/build-engine.sh iphoneos|iphonesimulator [arm64|x86_64]
set -euo pipefail
cd "$(dirname "$0")/.."
sdk=${1:-iphonesimulator}
arch=${2:-arm64}
min=26.0
case $arch in arm64) goarch=arm64 ;; x86_64) goarch=amd64 ;; *) echo "arch $arch" >&2; exit 2 ;; esac
case $sdk in
  iphoneos) target="$arch-apple-ios$min" ;;
  iphonesimulator) target="$arch-apple-ios$min-simulator" ;;
  *) echo "sdk $sdk" >&2; exit 2 ;;
esac
out="$PWD/build/engine/$sdk"
mkdir -p "$out"
root=$(cd .. && pwd)
sysroot=$(xcrun --sdk "$sdk" --show-sdk-path)
clang=$(xcrun --sdk "$sdk" --find clang)

(cd "$root" && GOOS=ios GOARCH=$goarch CGO_ENABLED=1 CC="$clang -target $target -isysroot $sysroot" \
  go build -trimpath -buildmode=c-archive \
  -ldflags "-s -w -X github.com/egoist/mygo.production=1" \
  -o "$out/libgodwit.a" ./cmd/godwit-ios)
cp Engine/module.modulemap "$out/"

# The module cache is read-only, and Xcode writes into a local package.
mygo=$(cd "$root" && go list -m -f '{{.Dir}}' github.com/egoist/mygo)
rm -rf build/Sqlitecore
mkdir -p build
cp -R "$mygo/plugins/sqlite/internal/sqlitecore/swift" build/Sqlitecore
chmod -R u+w build/Sqlitecore
ls -lh "$out"
