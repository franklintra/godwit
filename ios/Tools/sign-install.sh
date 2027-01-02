#!/bin/bash
# Signs the app GitHub built and installs it, on Franklin's Mac.
#
# Usage: Tools/sign-install.sh [-r RUN_ID | -a DIR] [UDID ...]
#   -r  the run of fork-ios.yml to take; without it, the newest whose device build is there
#   -a  a folder that holds Godwit.app and Entitlements/ already
# Without a UDID it installs on the iPhone of iphone-signing (DEVICE_UDID in its .env).
# The device is unlocked, in Developer Mode, on USB or on the Mac's network.
#
# The certificate goes into a throwaway keychain, deleted at the end. codesign only
# sees the keychains of the search list, so it joins the list while this runs.
set -euo pipefail
cd "$(dirname "$0")/.."
REPO=franklintra/godwit
TEAM=PR275K8GK8
SIGNING="$HOME/Developer/iphone-signing"
PROFILES=Tools/profiles

run='' from=''
while getopts r:a: option; do
  case $option in
    r) run=$OPTARG ;;
    a) from=$OPTARG ;;
    *) exit 2 ;;
  esac
done
shift $((OPTIND - 1))
[ $# -gt 0 ] || set -- "$(grep '^DEVICE_UDID=' "$SIGNING/.env" | cut -d= -f2)"

WORK=$(mktemp -d)
KC="$WORK/godwit-signing.keychain-db"
KCPASS=$(openssl rand -hex 16)
KEYCHAINS=()
while IFS= read -r line; do KEYCHAINS+=("$line"); done < <(security list-keychains -d user | sed 's/^ *"//; s/"$//')
cleanup() {
  security list-keychains -d user -s "${KEYCHAINS[@]}"
  security delete-keychain "$KC" 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

# The app, from the workflow's artifact.
if [ -z "$from" ]; then
  from="$WORK/build"
  # Only a run that someone who may write to the repository started. A pull request runs the workflow it
  # carries, under the same name, and this app would get the keychain of the one it replaces.
  ours='select(.event == "push" or .event == "workflow_dispatch")'
  if [ -n "$run" ]; then
    [ -n "$(gh run view "$run" -R "$REPO" --json databaseId,event -q "$ours | .databaseId")" ] || { echo "run $run was not started from $REPO itself" >&2; exit 1; }
    gh run download "$run" -R "$REPO" -p 'Godwit-iOS-*' -D "$WORK/artifact"
  else
    # A run whose simulator job failed can still hold a good device build.
    for run in $(gh run list -R "$REPO" -w fork-ios.yml -s completed -L 20 --json databaseId,event -q ".[] | $ours | .databaseId"); do
      gh run download "$run" -R "$REPO" -p 'Godwit-iOS-*' -D "$WORK/artifact" 2>/dev/null && break
    done
  fi
  zip=$(find "$WORK/artifact" -name 'Godwit-iOS.zip' 2>/dev/null | head -1 || true)
  [ -n "$zip" ] || { echo "no device build found on GitHub (Godwit-iOS-*)" >&2; exit 1; }
  echo "run $run"
  ditto -x -k "$zip" "$from"
fi
APP="$WORK/Godwit.app"
ditto "$from/Godwit.app" "$APP"
ENTITLEMENTS="$from/Entitlements"

# Profiles that list every device asked for.
for slug in app widgets share notify; do [ -f "$PROFILES/$slug.mobileprovision" ] || { Tools/provision.py "$@"; break; }; done
security cms -D -i "$PROFILES/app.mobileprovision" > "$WORK/profile.plist"
for udid in "$@"; do
  grep -q "<string>$udid</string>" "$WORK/profile.plist" || { Tools/provision.py "$@"; break; }
done

openssl x509 -inform DER -in "$SIGNING/certs/dev.cer" -out "$WORK/dev.pem"
# macOS reads only the old encryption: OpenSSL 3 needs -legacy for it, Apple's LibreSSL knows no other.
legacy=()
openssl version | grep -q LibreSSL || legacy=(-legacy)
openssl pkcs12 -export ${legacy[@]+"${legacy[@]}"} -inkey "$SIGNING/certs/dev.key" -in "$WORK/dev.pem" \
  -out "$WORK/dev.p12" -passout pass:"$KCPASS" -name godwit
security create-keychain -p "$KCPASS" "$KC"
security set-keychain-settings "$KC"
security unlock-keychain -p "$KCPASS" "$KC"
security import "$WORK/dev.p12" -k "$KC" -P "$KCPASS" -T /usr/bin/codesign >/dev/null
security import "$SIGNING/certs/AppleWWDRCAG4.cer" -k "$KC" >/dev/null
security set-key-partition-list -S apple-tool:,apple: -s -k "$KCPASS" "$KC" >/dev/null
security list-keychains -d user -s "$KC" "${KEYCHAINS[@]}"
IDENTITY=$(openssl x509 -in "$WORK/dev.pem" -noout -fingerprint -sha1 | cut -d= -f2 | tr -d :)

sign() { # bundle, profile, entitlements
  local id plist="$WORK/entitlements.plist"
  id=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$1/Info.plist")
  cp "$PROFILES/$2.mobileprovision" "$1/embedded.mobileprovision"
  # The target's own entitlements, with what Xcode would add from the profile.
  sed "s/\$(AppIdentifierPrefix)/$TEAM./g" "$ENTITLEMENTS/$3.entitlements" > "$plist"
  /usr/libexec/PlistBuddy -c "Add :application-identifier string $TEAM.$id" "$plist"
  /usr/libexec/PlistBuddy -c "Add :com.apple.developer.team-identifier string $TEAM" "$plist"
  /usr/libexec/PlistBuddy -c "Add :get-task-allow bool true" "$plist"
  codesign --force --timestamp=none --keychain "$KC" -s "$IDENTITY" --entitlements "$plist" "$1"
}

# Nested code first: what holds it is sealed over its signature.
while IFS= read -r -d '' code; do
  codesign --force --timestamp=none --keychain "$KC" -s "$IDENTITY" "$code"
done < <(find "$APP" -depth \( -name '*.dylib' -o -name '*.framework' \) -print0)
sign "$APP/PlugIns/Widgets.appex" widgets Widgets
sign "$APP/PlugIns/Share.appex" share Share
sign "$APP/PlugIns/Notify.appex" notify Notify
sign "$APP" app Godwit
codesign --verify --deep --strict "$APP"

failed=0
for udid in "$@"; do
  # devicectl sometimes waits for ever on a device it sees: the alarm ends it.
  if perl -e 'alarm shift; exec @ARGV' 240 xcrun devicectl device install app --device "$udid" "$APP"; then
    echo "installed on $udid"
  elif echo "devicectl failed, trying pymobiledevice3" && pymobiledevice3 apps install --developer --udid "$udid" "$APP"; then
    echo "installed on $udid (pymobiledevice3)"
  else
    echo "NOT installed on $udid" >&2
    failed=1
  fi
done
exit $failed
