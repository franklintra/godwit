#!/bin/bash
# Installs the app in an iPhone and an iPad simulator, starts it with
# --self-test and waits for "GODWIT ready". Leaves build/console.log,
# build/shot-*.png and, after a crash, build/crash/.
# Usage: Tools/run-simulator.sh path/to/Godwit.app
set -uo pipefail
cd "$(dirname "$0")/.."
app=$1
bundle=org.tranie.godwit
codesign -s - --force --deep "$app" 2>/dev/null
: > build/console.log
status=0
for kind in iPhone iPad; do
  id=$(xcrun simctl list devices available -j | python3 -c '
import json, sys
d = json.load(sys.stdin)["devices"]
print([x["udid"] for k in sorted(d) if "iOS" in k for x in d[k] if sys.argv[1] in x["name"]][0])' $kind) || { echo "no $kind simulator"; status=1; continue; }
  xcrun simctl boot "$id"
  xcrun simctl bootstatus "$id" -b | tail -1
  xcrun simctl install "$id" "$app" || { status=1; continue; }
  out="$PWD/build/console-$kind.log"
  : > "$out"
  # A simulator that has just booted refuses a launch now and then.
  for _ in 1 2 3; do
    xcrun simctl launch --terminate-running-process --stdout="$out" --stderr="$out" "$id" $bundle --self-test && break
    sleep 5
  done
  for _ in $(seq 60); do grep -q '^GODWIT' "$out" && break; sleep 1; done
  sleep 2
  xcrun simctl io "$id" screenshot "build/shot-$kind.png" 2>/dev/null
  { echo "== $kind"; cat "$out"; } | tee -a build/console.log
  if ! grep -q 'GODWIT ready' "$out"; then
    status=1
    xcrun simctl spawn "$id" log show --last 3m --style compact --predicate 'process == "Godwit"' 2>/dev/null | tail -60
  fi
  xcrun simctl shutdown "$id"
done
reports=$(find ~/Library/Logs/DiagnosticReports -name 'Godwit*' -mmin -20 2>/dev/null)
if [ -n "$reports" ]; then
  mkdir -p build/crash
  echo "$reports" | while read -r f; do cp "$f" build/crash/; head -c 6000 "$f"; done
  status=1
fi
exit $status
