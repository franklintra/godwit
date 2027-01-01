#!/bin/bash
# Installs a debug build in an iPhone and an iPad simulator. First it starts the app
# empty (--self-test: "GODWIT ready"), then with the made-up mail of
# core/internal/testmail/demo, once per screen, and takes a picture of each.
# Leaves build/console.log, build/shots/ and, after a crash, build/crash/.
# Usage: Tools/run-simulator.sh path/to/Godwit.app   (build/demo is the mail server)
set -uo pipefail
cd "$(dirname "$0")/.."
app=$1
bundle=org.tranie.godwit
# The names are App/Demo.swift's, which has more: thread bill reply compose masked search sidebar accounts filters archive swipes storage
# wit wit-answer wit-approval wit-cleanup wit-panel wit-summary wit-compose wit-settings wit-setup.
# Each costs about 7 s of a paid machine: at most 14 here and 8 for the iPad, each new screen in light and in dark on one of them.
screens="inbox sidebar thread foreign invitation wit:dark wit-answer wit-approval wit-panel wit-summary wit-compose wit-settings wit-setup:dark"
pad_screens="pad-mail pad-mail:dark pad-several foreign wit-answer wit-panel:dark pad-window pad-compose"
mkdir -p build/shots
rm -f build/shots/*
# A debug app also looks for its frameworks where it was built, and would load
# SQLite twice on this machine: leave it only the copy inside the app.
rm -rf "$(dirname "$app")/PackageFrameworks"

start() { # simulator, output file; a simulator that has just booted refuses a launch now and then
  : > "$2"
  for _ in 1 2 3; do
    xcrun simctl launch --terminate-running-process --stdout="$2" --stderr="$2" "$1" $bundle --self-test -AppleLanguages "(fr)" -AppleLocale fr_CH && return
    sleep 3
  done
}

waitfor() { for _ in $(seq "$3"); do grep -q "$1" "$2" && return; sleep 0.5; done; return 1; }

run() {
  local kind=$1 status=0 id out screen look demo
  id=$(xcrun simctl list devices available -j | python3 -c '
import json, re, sys
d = json.load(sys.stdin)["devices"]
newest = sorted((k for k in d if ".iOS-" in k), key=lambda k: [int(n) for n in re.findall(r"\d+", k)], reverse=True)
# A Pro iPhone and the 13-inch iPad Air first, the kinds in daily use.
want = {"iPhone": r"iPhone \d+ Pro$", "iPad": r"iPad Air 13"}[sys.argv[1]]
found = [x for k in newest for x in d[k] if sys.argv[1] in x["name"]]
best = next((x for x in found if re.search(want, x["name"])), found[0])
print(best["name"], file=sys.stderr)
print(best["udid"])' $kind) || { echo "no $kind simulator"; return 1; }
  xcrun simctl boot "$id"
  xcrun simctl bootstatus "$id" -b | tail -1
  xcrun simctl status_bar "$id" override --time 9:41 --batteryState charged --batteryLevel 100
  xcrun simctl install "$id" "$app" || return 1
  out="$PWD/build/console-$kind.log"
  start "$id" "$out"
  if ! waitfor '^GODWIT ready' "$out" 120; then
    xcrun simctl spawn "$id" log show --last 3m --style compact --predicate 'process == "Godwit"' 2>/dev/null | tail -60
    xcrun simctl shutdown "$id"
    return 1
  fi
  sleep 1
  xcrun simctl io "$id" screenshot "build/shots/$kind-empty.png" 2>/dev/null

  demo="$PWD/build/demo-$kind.json"
  rm -f "$demo"
  build/demo "$demo" & local server=$!
  for _ in $(seq 50); do [ -s "$demo" ] && break; sleep 0.1; done
  export SIMCTL_CHILD_GODWIT_DEMO=$demo
  [ $kind = iPad ] && screens=$pad_screens
  for screen in $screens; do
    look=light
    case $screen in *:dark) look=dark ;; esac
    xcrun simctl ui "$id" appearance $look
    export SIMCTL_CHILD_GODWIT_SCREEN=${screen%:*} SIMCTL_CHILD_GODWIT_LOOK=${screen#*:}
    start "$id" "$out.$screen"
    if ! waitfor '^GODWIT demo' "$out.$screen" 120 || ! grep -q '^GODWIT demo ready' "$out.$screen"; then
      status=1
      echo "$screen: $(grep '^GODWIT' "$out.$screen" | tr '\n' ' ')"
    fi
    xcrun simctl io "$id" screenshot "build/shots/$kind-${screen/:/-}.png" 2>&1 | grep -v -i 'note:\|detected\|wrote'
    grep -q 'keychain_unavailable' "$out.$screen" && break # every other screen fails the same way
  done
  kill $server
  xcrun simctl shutdown "$id"
  return $status
}

# Both at once, each with its own log.
run iPhone > build/run-iPhone.log 2>&1 & phone=$!
run iPad > build/run-iPad.log 2>&1 & pad=$!
status=0
wait $phone || status=1
wait $pad || status=1
for kind in iPhone iPad; do echo "== $kind"; cat "build/run-$kind.log" build/console-$kind.log*; done | tee build/console.log
reports=$(find ~/Library/Logs/DiagnosticReports -name 'Godwit*' -mmin -20 2>/dev/null)
if [ -n "$reports" ]; then
  mkdir -p build/crash
  echo "$reports" | while read -r f; do cp "$f" build/crash/; head -c 6000 "$f"; done
  status=1
fi
exit $status
