#!/bin/bash
# Tools/typecheck.sh on Franklin's Mac, from the VPS (`mac` command), one at a time.
# Usage: Tools/typecheck-remote.sh [target...]
set -euo pipefail
cd "$(dirname "$0")/.."
name=$(git rev-parse --abbrev-ref HEAD | tr -c 'A-Za-z0-9\n' '-')
tgz=$(mktemp --suffix=.tgz)
trap 'rm -f "$tgz"' EXIT
tar czf "$tgz" --exclude=build --exclude=.build --exclude='*.xcodeproj' .
exec 9>"${TMPDIR:-/tmp}/godwit-ios-typecheck.lock"
flock 9
dir="Library/Caches/godwit-ios-check/$name"
mac run "mkdir -p ~/$dir/src" >/dev/null </dev/null
mac put "$tgz" "~/$dir/src.tgz" >/dev/null </dev/null
# Keep build/typecheck: the module of GodwitKit is reused.
mac run --timeout 110 "cd ~/$dir/src && find . -mindepth 1 -maxdepth 1 ! -name build -exec rm -rf {} + && tar xzf ../src.tgz && for t in ${*:-Godwit}; do echo \"== \$t\"; Tools/typecheck.sh \$t || exit 1; done && echo TYPECHECK OK" </dev/null
