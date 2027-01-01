#!/bin/bash
# Checks the app against the iOS SDK, without building it, on a Mac: types, and
# what the compiler finds after them (exclusive access, use before a value).
# Usage: Tools/typecheck.sh [target]   (default: Godwit; see project.yml)
# Godwit:debug also checks what only a debug build has (App/Demo.swift).
# It takes well under a minute and 1 GB, so it may run on Franklin's Mac;
# a real build runs on GitHub (.github/workflows/fork-ios.yml).
set -euo pipefail
cd "$(dirname "$0")/.."
arg=${1:-Godwit}
target=${arg%:debug}
sdk=$(xcrun --sdk iphonesimulator --show-sdk-path)
triple=arm64-apple-ios26.0-simulator
mods=build/typecheck
mkdir -p "$mods/engine"
kit=$(cat $(find GodwitKit/Sources -name '*.swift' | sort) | shasum | cut -d' ' -f1)
if [ "$(cat "$mods/kit.sum" 2>/dev/null)" != "$kit" ]; then
  xcrun swiftc -emit-module -module-name GodwitKit -parse-as-library -swift-version 6 -target $triple -sdk "$sdk" \
    -emit-module-path "$mods/GodwitKit.swiftmodule" $(find GodwitKit/Sources -name '*.swift')
  echo "$kit" > "$mods/kit.sum"
fi
# The engine's C interface, without the engine.
cp Engine/module.modulemap Engine/libgodwit.h "$mods/engine/"
dirs=$target
[ -d Shared ] && dirs="$dirs Shared"
flags=()
[ "$target" = Godwit ] || flags+=(-application-extension)
[ "$arg" = "$target" ] || flags+=(-D DEBUG)
/usr/bin/time -l xcrun swiftc -emit-sil -wmo -Onone -o /dev/null -parse-as-library -module-name "$target" -swift-version 6 -target $triple -sdk "$sdk" \
  -I "$mods" -I "$mods/engine" ${flags[@]+"${flags[@]}"} $(find $dirs -name '*.swift') 2> >(tee "$mods/out.txt" | grep -v -E '^ +[0-9]+  ' >&2)
grep -E 'real|maximum resident|peak memory' "$mods/out.txt" || true
