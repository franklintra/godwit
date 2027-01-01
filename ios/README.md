# Godwit for iPhone and iPad

The decisions, the parts and the contracts are in [docs/ios.md](../docs/ios.md). This file says how to
build, sign, install and debug the app.

## Build

GitHub builds the app: push to `feat/ios` or to a `build-ios/**` branch. `.github/workflows/fork-ios.yml`
runs it in the simulators and keeps the unsigned device build as the artifact `Godwit-iOS-<sha>` for 14 days.

On a Mac with Xcode 26 and XcodeGen:

```sh
ios/Tools/build-engine.sh iphonesimulator arm64
cd ios && xcodegen generate
xcodebuild -project Godwit.xcodeproj -scheme Godwit -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```

`Tools/typecheck.sh <target>` checks the types only. `Tools/typecheck-remote.sh Godwit Widgets Share Notify`
does it from the VPS. The version is `MARKETING_VERSION` in `project.yml`: change it when the fork takes a new
upstream release. The build number is GitHub's run number.

## Sign and install

On Franklin's Mac, with `gh` signed in and `~/Developer/iphone-signing` there. The team `PR275K8GK8` belongs to
someone else: the App IDs and the profiles are all named "godwit …".

1. Run `ios/Tools/provision.py` once. It creates the App IDs and the profiles for the iPhone and the iPad. Run it
   again for a new device or a new capability.
2. Run `ios/Tools/sign-install.sh [UDID ...]`. It takes the newest device build from GitHub, signs it and
   installs it. Without a UDID it installs on the iPhone. `-r <run>` takes one run, and `-a <folder>` takes a
   build that is on the disk.

The device must be unlocked and in Developer Mode. The profiles last one year.

The app and its extensions share the keychain group `PR275K8GK8.org.tranie.godwit.shared` (`Shared/SharedStore.swift`).
The app's own group comes first in `Entitlements/Godwit.entitlements`, so new secrets of the engine land in it. Keep that order.

`aps-environment` and `GodwitAPNsEnvironment` are both `development`, because a development profile gives
tokens of Apple's sandbox. Change them together.

## Debug

- Start the app: `xcrun devicectl device process launch --terminate-existing --console --device <UDID> org.tranie.godwit`.
- Engine log: `xcrun devicectl device copy from --device <UDID> --domain-type appDataContainer --domain-identifier org.tranie.godwit --source "Library/Application Support/Godwit" --destination <folder>`.
  It also copies the mail database: delete the folder after use.
- A push stays "Nouveau message": the extension did not find the key, or the key is not the relay's. Turn the
  notifications off and on in the app's settings.
- No push at all: ask the relay `GET /v1/health`, then look at its log for the device's token.
- Background refresh, in Xcode's debugger: `e -l objc -- (void)[[BGTaskScheduler sharedScheduler] _simulateLaunchForTaskWithIdentifier:@"org.tranie.godwit.refresh"]`.

## Icon

`Tools/make-icon.py` draws the light, dark and tinted icons from `assets/logo.svg`.

`Tools/brand-icons.py` fills `Assets.xcassets/Brands`, the mail providers' marks. They are the desktop's
(`internal/icons/brands`, redrawn for Godwit, Apache-2.0). Proton's comes from simple-icons (CC0-1.0). The logos
are their owners' trademarks. Run it again after a change to the desktop's marks, with `AccountBrand.swift`.
