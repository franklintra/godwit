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
# A debug app also looks for its frameworks where it was built, and would load
# SQLite twice on this machine: leave it only the copy inside the app.
rm -rf "$(dirname "$app")/PackageFrameworks"
run() {
  local kind=$1 status=0 id out
  id=$(xcrun simctl list devices available -j | python3 -c '
import json, re, sys
d = json.load(sys.stdin)["devices"]
newest = sorted((k for k in d if ".iOS-" in k), key=lambda k: [int(n) for n in re.findall(r"\d+", k)], reverse=True)
print([x["udid"] for k in newest for x in d[k] if sys.argv[1] in x["name"]][0])' $kind) || { echo "no $kind simulator"; return 1; }
  xcrun simctl boot "$id"
  xcrun simctl bootstatus "$id" -b | tail -1
  xcrun simctl install "$id" "$app" || return 1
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
  if ! grep -q 'GODWIT ready' "$out"; then
    status=1
    xcrun simctl spawn "$id" log show --last 3m --style compact --predicate 'process == "Godwit"' 2>/dev/null | tail -60
  fi
  xcrun simctl shutdown "$id"
  return $status
}
# Both at once, each with its own log.
run iPhone > build/run-iPhone.log 2>&1 & phone=$!
run iPad > build/run-iPad.log 2>&1 & pad=$!
status=0
wait $phone || status=1
wait $pad || status=1
for kind in iPhone iPad; do echo "== $kind"; cat "build/run-$kind.log" "build/console-$kind.log"; done | tee build/console.log
reports=$(find ~/Library/Logs/DiagnosticReports -name 'Godwit*' -mmin -20 2>/dev/null)
if [ -n "$reports" ]; then
  mkdir -p build/crash
  echo "$reports" | while read -r f; do cp "$f" build/crash/; head -c 6000 "$f"; done
  status=1
fi
exit $status
