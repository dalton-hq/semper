# Semper for iPhone and Android

The phone app is the same React app as the browser and the desktop (`web/`), bundled in a Capacitor shell (DECISIONS 048, 225). It pairs with one computer that runs Semper, reaches it over your home network or your tailnet, opens the Inbox and answers asks. Each answer is signed on the phone with a key behind Face ID or a fingerprint (DECISIONS 223).

Status, 2026-12-14: the computer's side, the link core, the web side and the Android app are built and tested. The Android app runs in the emulator on a Mac, paired with a scratch Semper: it pairs from a pasted link, opens the Inbox, answers an ask with a signed answer, and goes back to the pairing screen when the computer unpairs it ("The local lab" below). iOS is not built: it needs Xcode, which needs an Apple ID. See "What is not built" and "HUMAN checkpoints" below.

## How the pieces fit

```
phone                                              your computer
┌──────────────────────────────┐                   ┌─────────────────────────────┐
│ web view: web/src, bundled   │                   │ semper serve                │
│   window.semperPhone         │                   │   127.0.0.1:7724  local door│
│   (lib/capacitorBridge.ts)   │                   │   :7726 device door (TLS 1.3│
│        │ fetch + X-Semper-Link│                   │    mutual, home network and │
│        ▼                     │   pinned mTLS     │    tailnet peers only)      │
│ 127.0.0.1:random  mirror ────┼──────────────────▶│   devices, pairing, signed  │
│ (Go link core, gomobile)     │  home network or  │   answers                   │
│ SemperLink plugin            │  tailnet          └─────────────────────────────┘
│ SemperKeys plugin: approval  │
│   key in Secure Enclave or   │
│   StrongBox                  │
└──────────────────────────────┘
```

- **The link core** is Go: `internal/link` (pairing, pinned TLS, the route list, the loopback mirror) and `internal/link/mobile` (the phone's calls into it). gomobile cannot bind an internal package, so it binds `apps/mobile/semperlink`, which forwards each call; a test fails when the two drift (DECISIONS 240). The same code pairs in the daemon's tests.
- **The mirror** listens on 127.0.0.1 on the phone, answers only the app's origins (`capacitor://localhost` on iOS, `https://localhost` on Android), asks for a key made at each launch, and passes only the calls a device may make (`devices.DeviceProcedures`).
- **The web view** finds `window.Capacitor.Plugins` and installs `window.semperPhone` (`web/src/lib/capacitorBridge.ts`). Before pairing it shows `components/PhonePair.tsx`; after, the normal app with every answer signed.

## The two plugins

Both are small, native, and the only native code besides the notification extension. Bytes travel as base64.

### SemperLink

| Method | Does |
| --- | --- |
| `paired() → { paired, computer?, daemonId?, deviceId? }` | Reads the kept pairing (Keychain or Keystore) |
| `startMirror() → { baseUrl, token }` | `mobile.StartMirror(pairedJSON, tlsKeyDER)`; keeps one mirror per launch |
| `scan() → { link? }` | Opens the camera for the QR code (the official barcode scanner); `link` empty when closed. **Android: not built yet.** It rejects with `ScanUnavailable` and a sentence the pairing screen shows; the pasted link is the way in |
| `pair({ link }) → { computer, daemonId, deviceId }` | Makes the TLS key (`mobile.NewTLSKey`) and the approval key if missing, then `mobile.Pair` with where the approval key lives, as `SemperKeys.canApprove` reports it (`secure_enclave` on iOS; `strongbox`, `tee` or `software` on Android; empty with no approval key), which the computer's Devices shows (DECISIONS 271); emits `checkCode` `{ code }` while the computer waits for the click; keeps the pairing JSON and the TLS key in the Keychain (`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`) or the Keystore |
| `forget()` | Drops the pairing, the TLS key and the approval key |

### SemperKeys

| Method | Does |
| --- | --- |
| `canApprove() → { value, keyStore? }` | `value`: true when a biometric or device code is set up, so the approval key can exist. `keyStore`: where the key lives or would live, `secure_enclave`, `strongbox`, `tee` or `software`, as the hardware reports it. The app shows anything but the Secure Enclave or StrongBox as the failed light with "Degraded" (DECISIONS 242) |
| `signApproval({ message, prompt }) → { signature }` | Signs `message` with the approval key: ECDSA P-256, SHA-256, signature in ASN.1 DER. iOS: a Secure Enclave key with `.biometryCurrentSet` access control, `SecKeyCreateSignature(.ecdsaSignatureMessageX962SHA256)`, the prompt as `LAContext.localizedReason`. Android: a StrongBox (or TEE) Keystore key with `setUserAuthenticationRequired(true)` and a `BiometricPrompt` with a `CryptoObject` per signature; a fingerprint, a face or, from Android 11, the device code. Rejects with code `SignCancelled` when the person cancels |

The approval key's public half (PKIX DER) goes to the computer once, in the pairing claim. The private half never leaves the secure hardware and never reaches Go or the web view.

## Settings each native project needs

- iOS `Info.plist`: `NSCameraUsageDescription` ("Semper scans the pairing code on your computer."), `NSFaceIDUsageDescription` ("Semper asks for Face ID before it sends an answer."), `NSLocalNetworkUsageDescription` ("Semper reaches your computer on your home network."), and App Transport Security `NSAllowsLocalNetworking` for the loopback mirror. Nothing allows arbitrary loads.
- Android, done: `res/xml/network_security_config.xml` allows cleartext to `127.0.0.1` only; `USE_BIOMETRIC`; `allowBackup` off, so a pairing never moves to another phone. `CAMERA` and `POST_NOTIFICATIONS` come with scanning and push, not before.
- Push (DECISIONS 226): the iOS notification category `SEMPER_ASK` with two actions, Approve and Deny, each `.authenticationRequired`; a notification service extension that opens the sealed notice with `mobile.OpenNotice`. Android: a messaging service that builds the notification from the data message, with the same two actions behind `BiometricPrompt`.

## Build it

### Android

`apps/mobile/android` is committed (DECISIONS 241). One target builds the debug APK:

```
make android-debug      # apps/mobile/android/app/build/outputs/apk/debug/app-debug.apk
```

It builds the web app, binds the Go link core with gomobile into `android/app/libs/semperlink.aar` (`apps/mobile/semperlink`, DECISIONS 240), copies the web app in with `cap copy android`, then runs Gradle. `ANDROID_TARGETS="android/arm64 android/amd64"` adds an Intel emulator's ABI. The tools, none of which needs an account, sudo or a sign-in:

| Tool | Version | From |
| --- | --- | --- |
| JDK | 21.0.13.1 | `brew install openjdk@21` (a formula: no sudo) |
| Android command-line tools | 24.0 | `commandlinetools-mac_arm64-17093898_latest.zip` from dl.google.com, unpacked to `~/Library/Android/sdk/cmdline-tools/latest` |
| platform-tools (adb) | 37.0.3 | `sdkmanager --no-metrics "platform-tools"` |
| Emulator | 37.3.10 | `sdkmanager --no-metrics "emulator"` |
| Platform | android-37.0 | `sdkmanager --no-metrics "platforms;android-37.0"` |
| Build tools | 36.0.0 | Gradle installs it on the first build (AGP 9.4.1 asks for 36.0.0). 37.0.0 is not needed |
| NDK | r29, 29.0.14206865 | `sdkmanager --no-metrics "ndk;29.0.14206865"` |
| System image | Android 17 (API 37), Google APIs, arm64-v8a | `sdkmanager --no-metrics "system-images;android-37.0;google_apis;arm64-v8a"` |
| Gradle | 9.8.2 | the wrapper, on first build |
| gomobile, gobind | x/mobile 47699113848a (2026-11-17) | `apps/mobile/gomobile/go.mod`, built into `bin/tools` |
| Capacitor | 9.0.0 | `apps/mobile/package.json` |

`sdkmanager` is now Google's "Android CLI" and sends usage data unless given `--no-metrics`. Its license prompt no longer appears. The first build downloads Gradle 9.8.2 (about 220 MB) and the Maven dependencies (about 130 MB) and takes a few minutes; later builds take seconds.

The plugins' own tests run on a device or the emulator: `cd apps/mobile/android && ./gradlew connectedDebugAndroidTest` (`KeepTest`: a sealed value comes back and is not kept in the clear, a value moved under another name does not open, the key store is said as the Keystore reports it).

### iOS

Not generated yet. It needs full Xcode from the App Store, which needs an Apple ID (HUMAN, below). Then: `pnpm add @capacitor/ios@9`, `pnpm exec cap add ios`, `gomobile bind -target ios -o ios/App/SemperLink.xcframework github.com/dalton-hq/semper/apps/mobile/semperlink` from `apps/mobile/gomobile`, the two plugins in Swift as the tables above say, and the `Info.plist` lines.

## The local lab: the phone app in the Android emulator

No account and no phone: the debug APK in the emulator, paired with a scratch Semper on this Mac. Nothing touches `~/.semper` or the Semper you use.

```
# 1. A scratch Semper: its own home (its own keychain service, DECISIONS 234), ports away from 7724 to 7727.
#    The home's path must be short: macOS caps a socket path at 104 bytes.
SEMPER_HOME=/tmp/semlab TZ=Europe/London bin/semper serve --provider mock --scenario demo --port 7734 --device-port 7736

# 2. The emulator, headless, with a device code (so the approval key can exist) and the screen kept on.
avdmanager create avd -n semper-lab -k "system-images;android-37.0;google_apis;arm64-v8a" -d pixel_7
emulator -avd semper-lab -no-window -no-audio -no-boot-anim -gpu swiftshader_indirect -no-snapshot &
adb wait-for-device; adb shell locksettings set-pin 1111; adb shell svc power stayon true

# 3. Install and open.
make android-debug && adb install -r apps/mobile/android/app/build/outputs/apk/debug/app-debug.apk
adb shell am start -n com.daltonhq.semper/.MainActivity

# 4. Pair: the emulator's camera cannot see your screen, so hand it the link.
SEMPER_HOME=/tmp/semlab bin/semper pair      # prints the link and waits; type yes when both codes match
adb shell input tap <x> <y>                   # the "Or paste the link" field
adb shell input text "'semper://pair?...'"    # the whole link, in single quotes inside double quotes

# 5. Answer an ask in the app (scout's "Which source should I read first tomorrow?" answers from Semper).
#    The prompt asks for the device code: adb shell input text 1111; adb shell input keyevent 66
# 6. Unpair on the computer: the phone goes back to the pairing screen within seconds.
SEMPER_HOME=/tmp/semlab bin/semper devices unpair <name>

adb exec-out screencap -p > shot.png          # a screenshot at any step
adb shell pm clear com.daltonhq.semper        # forget everything on the phone
adb emu kill                                  # when done
```

Every mock runs in demo mode and keeps nothing: each start has a new database and a new door key, so pair again after a restart (clear the app first: the old pairing pins the old key). `demo` has asks that Semper answers itself. Without `TZ` the mock's demo seed fails on the zone name "Local" and the Inbox starts thinner.

Things to know in the lab:

- The fingerprint and device code prompt is a secure window: `screencap` draws it black. `adb shell uiautomator dump` still reads its text.
- `adb shell input text` leaves what it types in adbd's log on the emulator, the pairing link too. The link works once, for 5 minutes; do not type a real one into an emulator you keep.
- A debug build lets you inspect the web view: `adb forward tcp:9222 localabstract:webview_devtools_remote_$(adb shell pidof com.daltonhq.semper)`, then `chrome://inspect`. The app logs no plugin call (DECISIONS 244).
- The emulator's Keystore is software, so the app shows "Degraded" for the approval key. That is the honest answer for the emulator, not a bug.

### What the computer sees of the emulator

The emulator reaches the computer through its own network process, which opens the connection from the computer itself. The pairing link names the computer's home-network address (`192.168.1.20:7736` in the lab), so the door sees that address at both ends and keeps it as home network; `semper devices` says "connected over the home network". `10.0.2.2`, the emulator's name for the computer, would arrive as loopback, which the door keeps too. So the lab needs no exception and the door's rule did not change (DECISIONS 243).

An unpaired phone is told so: the door's refusal carries `Semper-Device: unpaired`, and the app forgets the pairing and goes back to the pairing screen. After an unpair the door stays open a minute so the phone can hear it, then closes if no device is paired (DECISIONS 243).

## What is not built

- iOS: the project, the two plugins in Swift and the notification extension. They need Xcode, and a signing team for anything that runs on a phone.
- Scanning on Android: `scan()` says so and the pasted link is the way in. It needs the official barcode scanner plugin, or a scanner of our own, and `CAMERA`.
- Push delivery: needs Apple's APNs key and a Firebase project, and a decision on who forwards pushes (DECISIONS 226).
- Attachments and site icons on the phone: the web app loads them from its own origin, which on the phone is the bundle. They show as missing until the mirror serves them too.
- A way to forget the computer on the phone alone: a phone that was off when it was unpaired finds the door closed and keeps saying "Cannot reach your computer" (DECISIONS 243).
- A release build: signing, R8 settings for the bound Go classes, and the phone app's license notices (Capacitor, AndroidX, the link core's Go modules) before it ships.

## HUMAN checkpoints

- **Apple ID and Xcode:** full Xcode comes from the App Store, which needs an Apple ID. Nothing for iOS runs before it, not even the simulator.
- **Apple Developer Program, organization:** needs the organization's enrollment. Unlocks the bundle id (`com.daltonhq.semper` is a placeholder), signing on a real iPhone, TestFlight, the APNs key for Approve and Deny on the lock screen, and App Review.
- **Google Play Console, organization:** unlocks the package name, Play test tracks (a new personal account must run a 14-day closed test with 12 testers first), and with a Firebase project, FCM for push.
- **Firebase project:** FCM for push on Android. Skipped in the lab.
- **Test devices:** an iPhone with Face ID and an Android phone with a fingerprint and StrongBox, on the same network or tailnet as a computer that runs Semper. The emulator has no StrongBox, so the lab always shows the degraded light.
