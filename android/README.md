# RefConnect for Android

A native Android front end for RefConnect. The UI is Kotlin and Jetpack Compose. The D-STAR work runs in the same Go code as the desktop app (`internal/…`: protocol clients, router, DV Gateway Terminal framer, Last Heard list), compiled into an AAR with `gomobile bind`.

**Status: early milestone.** It covers an Icom IC-705 on USB OTG and a Kenwood TH-D75 on USB-C or Bluetooth (MMDVM, Reflector TERM mode), linking to REF (DPlus), XRF/XLX/URF (DExtra) or DCS reflectors, or to a repeater gateway. It shows link state with a link quality indicator (tap it for the last 5 minutes' packet loss), RX/TX lights, Last Heard and an activity log, and a foreground service keeps the link up with the screen off. Radio Check (in the radio card, while not linked) records your next transmission and plays it back to the radio. Not yet ported: APRS/DPRS, saved profiles, and DV port probing for unrecognised radios. The TH-D75 over Bluetooth hasn't yet been tried with a real radio.

## How it fits together

```
android/app (Kotlin)                         mobile/ (Go, gomobile bind → refconnect.aar)
──────────────────────                       ─────────────────────────────────────────────
MainActivity   Compose UI                    Engine      Connect / Disconnect / OpenRadio …
Core           owns the Engine, StateFlows ─▶  │ Listener ◀── log, link/radio state, heard (JSON)
UsbRadios      finds USB serial ports          ├─ radio.SerialRadio  (DV Gateway Terminal)
UsbSession     usb-serial-for-android port ◀──▶│    over portStream: SerialPort.write ⇄ Engine.feed
LinkService    foreground service, wake/Wi-Fi  ├─ router.Router
               locks for the session           ├─ dplus / dextra / xlx / dcs clients
                                               └─ ircDDB, heard.List
```

- Kotlin owns the USB port: it opens it at 38400 8N1 with DTR and RTS asserted (as the desktop's serial library does), writes the bytes the engine sends (`SerialPort.write`), and passes the bytes it reads to `Engine.feed`. On unplug it calls `Engine.portGone`.
- The IC-705 is a two-port CDC-ACM device. Port 1 is CI-V and port 2 (USB interface 2) is DV data, so the app picks port 2. It recognises the IC-705, ID-52 and ID-52 PLUS by USB ID (`res/xml/device_filter.xml`, `UsbRadios.kt`), matching `knownRadios` in `internal/radio/detect.go`.
- A session lasts from **Connect** to **Disconnect**, like the desktop. Connect opens the radio (asking for USB permission if needed), starts the link and starts `LinkService`. If the radio is unplugged mid-session, plugging it back in reopens it.

## Building

You need Go (version per `go.mod`), JDK 17, and the Android SDK with an NDK (Android Studio → SDK Manager → SDK Tools → NDK).

```bash
export ANDROID_HOME=~/Library/Android/sdk          # macOS default
export ANDROID_NDK_HOME=$ANDROID_HOME/ndk/<version> # if not found automatically

make android-aar   # gomobile bind ./mobile → android/app/libs/refconnect.aar
make android       # …then assembleDebug → android/app/build/outputs/apk/debug/app-debug.apk
```

Then either install the debug APK (`adb install -r android/app/build/outputs/apk/debug/app-debug.apk`), or open `android/` in Android Studio and run it. Rebuild the AAR after changing any Go code.

`android/gradlew` is a wrapper pinned to Gradle 8.11.1 (AGP 8.10 doesn't run on Gradle 9), so you don't need Gradle installed. CI uses Gradle 8.11.1 (`.github/workflows/ci.yml`, job **Android APK**), which builds the AAR and APK and uploads the debug APK as an artifact.

## Releasing to Google Play

Play takes a signed App Bundle (`.aab`) targeting API 36 or later. You sign it with your **upload key**; Play App Signing re-signs it with the key users' phones trust. The upload key never goes in the repository.

1. Create the upload key once and keep it outside the repo, with a backup (a lost upload key can be reset through Play support, but it takes days):

   ```bash
   keytool -genkeypair -v -keystore ~/Keys/refconnect-upload.jks -alias upload \
     -keyalg RSA -keysize 4096 -validity 10000
   ```

2. Point the build at it in `android/local.properties` (gitignored):

   ```properties
   refconnect.upload.storeFile=/Users/you/Keys/refconnect-upload.jks
   refconnect.upload.storePassword=…
   refconnect.upload.keyAlias=upload
   refconnect.upload.keyPassword=…
   ```

   CI can set `REFCONNECT_UPLOAD_STORE_FILE`, `_STORE_PASSWORD`, `_KEY_ALIAS` and `_KEY_PASSWORD` instead.

3. Build: `make android-release` → `android/app/build/outputs/bundle/release/app-release.aab`. Without a key the build stops rather than produce an unsigned bundle.

**Version codes.** `versionName` is the desktop version from `version.json` plus the commit, e.g. `0.20.0-498477` (`-dirty` when built with uncommitted changes). `versionCode` is `major*10000000 + minor*100000 + patch*1000 + build`, where build is the number of commits since the version's tag (`git describe`), so 0.20.0 nine commits on is 2000009. Every commit therefore gets a higher code for Play. To upload the same commit again, add `REFCONNECT_BUILD=1` (then 2, …) to `make android-release`. Without git or tags (a shallow clone) the name is the bare version and build is 0.

**First upload.** In Play Console, create the app, then go to Testing → Internal testing → Testers, create an email list with your Google account, and copy the opt-in link. Under Releases → Create new release, accept Play App Signing, upload the `.aab`, and start the rollout. Open the opt-in link on your phone, accept, and install from the Play Store.

The About page (Settings > About RefConnect) lists the bundled open-source components; their licence texts are in `app/src/main/assets/licenses/`. Update both when a dependency is added (`go list -deps ./mobile`, `app/build.gradle.kts`).

## Using it

**Icom IC-705 (USB)**

1. Radio: DV mode, then `MENU > 2 > DV GW > Gateway Select` = **External Gateway (USB (B))**, then `MENU > 2 > DV GW > <<Terminal Mode>>`.
2. Connect the IC-705's USB-B port to the phone with an OTG cable. Accept "Open RefConnect?" (tick *always* to skip the prompt next time).
3. Enter your callsign, pick the reflector and module, and tap **Connect**.

**Kenwood TH-D75 (Bluetooth or USB-C)**

1. Radio: `[985] Menu > Configuration > Interface > DV Gateway` = **Bluetooth** (or **USB** for a cable), then `[650] Menu > Digital > DV Gateway > DV Gateway Mode` = **Reflector TERM Mode**.
2. Bluetooth: put the radio in pairing mode and pair it from the phone's Bluetooth settings (the phone starts the pairing, as with a computer). In RefConnect, tap **Use a TH-D75 over Bluetooth** once to allow access to paired devices; the radio is then listed as *Kenwood TH-D75 · Bluetooth*. USB-C: connect it with an OTG cable as for the IC-705.
3. Pick it as the radio port and tap **Connect**.

If the status shows *No reply from the radio*, the radio is not in Terminal Mode / Reflector TERM mode, or the wrong port is selected. If the radio drops off during a session (unplugged, out of Bluetooth range, powered off), the link to the reflector stays up and RefConnect keeps reopening the radio every few seconds until it's back.

## Testing without a radio

An emulator for current Android (API 37, 16 KB pages) on an Apple Silicon Mac:

```bash
sdkmanager "emulator" "system-images;android-37.2;google_apis_ps16k;arm64-v8a"
avdmanager create avd -n RefConnect_API37 -k "system-images;android-37.2;google_apis_ps16k;arm64-v8a" -d pixel_9
emulator -avd RefConnect_API37 &
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

Or, from the repository root, `make emulate` does it all. It builds the debug APK, boots the emulator unless one is running, installs and starts the app, then runs the serial bridge below until Ctrl-C. The emulator keeps running after Ctrl-C. It finds the SDK and JDK at their Homebrew locations unless `ANDROID_HOME`/`JAVA_HOME` are set; `AVD=…` picks another emulator and `BRIDGE_FLAGS=-v` hex-dumps the radio traffic.

The emulator can't pass USB through (QEMU's USB passthrough is unusable on Apple Silicon), so debug builds can reach a radio plugged into the computer through a **serial bridge**:

```bash
# On the computer, with the IC-705 on USB in Terminal Mode:
go run ./cmd/serialbridge          # finds the DV data port; or -port /dev/cu.usbmodem…3
```

In the app, pick **Serial bridge 10.0.2.2:5705** as the radio port (or **… · TH-D75 (MMDVM)** for a TH-D75 on USB-C, bridged with `go run ./cmd/serialbridge -baud 115200`) (10.0.2.2 is the emulator's name for the computer's loopback) and Connect. The bridge passes the radio's bytes through untouched, so everything from the DV Gateway Terminal protocol up (polls, RX/TX, routing, Last Heard) is the real thing; only the USB layer (permission prompt, usb-serial-for-android, replug) is skipped. It opens the serial port only while the app is connected, serves one client at a time, and `-v` hex-dumps the traffic.

To use the bridge from a phone on the same network instead, run it with `-listen 0.0.0.0:5705` and build with `./gradlew assembleDebug -Prefconnect.bridge=<computer's IP>:5705`. Release builds have no bridge entry.

The Go side has host tests: `go test ./mobile`.
