BINARY  = refconnect
EXE     = refconnect.exe
APP     = RefConnect.app
ICON    = docs/antenna.png

# macOS linker warns about duplicate libraries; suppress with ldflags.
# Linux and Windows do not need this. Check $(OS) first because uname
# may not exist when make runs under cmd.exe/PowerShell.
ifeq ($(OS),Windows_NT)
  LDFLAGS =
else ifeq ($(shell uname -s),Linux)
  LDFLAGS =
else
  LDFLAGS = -ldflags="-extldflags=-Wl,-no_warn_duplicate_libraries"
endif

.PHONY: run build build-windows bundle icons-windows install-linux deb rpm appimage clean android-tools android-aar android android-release emulate

linux-packages:
	sudo apt install -y libxi-dev libxinerama-dev libxrandr-dev libxcursor-dev libxxf86vm-dev

build:
	@go build $(LDFLAGS) -o $(BINARY) .

icons-windows:
	@go install github.com/tc-hib/go-winres@latest
	@go-winres simply --icon $(ICON) --arch amd64 \
		--product-name RefConnect --product-version $(VERSION) --file-version $(VERSION) \
		--copyright "(C) 2026 Dave Streng (N4VR)"

# Windows GUI build (no console window) with the embedded icon, matching the
# release workflow. Requires MinGW gcc on PATH for cgo (e.g. C:\msys64\mingw64\bin).
# Go silently disables cgo when gcc is missing, which surfaces as a confusing
# "build constraints exclude all Go files" error from go-gl; forcing it on
# makes Go report the missing compiler instead.
build-windows: export CGO_ENABLED = 1
build-windows: icons-windows
	@go build -ldflags="-s -w -H=windowsgui" -o $(EXE) .

# Install a desktop entry + icon for the locally built binary (Linux only).
DATA_HOME ?= $(or $(XDG_DATA_HOME),$(HOME)/.local/share)
install-linux: build
	@install -Dm644 $(ICON) $(DATA_HOME)/icons/hicolor/32x32/apps/refconnect.png
	@mkdir -p $(DATA_HOME)/applications
	@sed 's|^Exec=.*|Exec="$(CURDIR)/$(BINARY)"|' configs/refconnect.desktop > $(DATA_HOME)/applications/refconnect.desktop

bundle: build
	@rm -rf $(APP)
	@mkdir -p $(APP)/Contents/MacOS
	@mkdir -p $(APP)/Contents/Resources
	@cp $(BINARY) $(APP)/Contents/MacOS/
	@cp configs/Info.plist $(APP)/Contents/
	@cp configs/Credits.rtf $(APP)/Contents/Resources/
	@plutil -replace CFBundleShortVersionString -string $(VERSION) $(APP)/Contents/Info.plist
	@plutil -replace CFBundleVersion -string $(VERSION) $(APP)/Contents/Info.plist
	@mkdir -p AppIcon.iconset
	@sips -z 16 16     $(ICON) --out AppIcon.iconset/icon_16x16.png
	@sips -z 32 32     $(ICON) --out AppIcon.iconset/icon_16x16@2x.png
	@sips -z 32 32     $(ICON) --out AppIcon.iconset/icon_32x32.png
	@sips -z 64 64     $(ICON) --out AppIcon.iconset/icon_32x32@2x.png
	@sips -z 128 128   $(ICON) --out AppIcon.iconset/icon_128x128.png
	@sips -z 256 256   $(ICON) --out AppIcon.iconset/icon_128x128@2x.png
	@sips -z 256 256   $(ICON) --out AppIcon.iconset/icon_256x256.png
	@sips -z 512 512   $(ICON) --out AppIcon.iconset/icon_256x256@2x.png
	@sips -z 512 512   $(ICON) --out AppIcon.iconset/icon_512x512.png
	@iconutil -c icns AppIcon.iconset --output $(APP)/Contents/Resources/AppIcon.icns
	@rm -rf AppIcon.iconset

run: bundle
	@open $(APP)

# Linux system packages; VERSION also stamps the macOS Info.plist (bundle) and
# the Windows .exe resources (icons-windows). VERSION defaults to version.json
# without the leading "v"; ARCH defaults to the Go arch (amd64/arm64). Requires nFPM v2.48.0:
#   go install github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.48.0
VERSION ?= $(shell sed -n 's/.*"version": *"v\{0,1\}\([^"]*\)".*/\1/p' version.json)
GOARCH  ?= $(shell go env GOARCH)
GOBIN   ?= $(shell go env GOPATH)/bin
NFPM    ?= $(GOBIN)/nfpm
deb: build
	@chmod +x packaging/scripts/*.sh
	@GLIBC_MIN=$$(sh packaging/glibc-min.sh $(BINARY)) VERSION=$(VERSION) ARCH=$(GOARCH) $(NFPM) package --packager deb --config packaging/nfpm.yaml --target .

rpm: build
	@chmod +x packaging/scripts/*.sh
	@GLIBC_MIN=$$(sh packaging/glibc-min.sh $(BINARY)) VERSION=$(VERSION) ARCH=$(GOARCH) $(NFPM) package --packager rpm --config packaging/nfpm.yaml --target .

appimage:
	@VERSION=$(VERSION) bash packaging/build-appimage.sh .

# --- Android (see android/README.md) ---------------------------------------
# android-aar binds the Go core (./mobile) into an AAR with gomobile, at the
# versions pinned by the tool directives in go.mod. Needs the Android SDK
# and NDK: set ANDROID_HOME, and ANDROID_NDK_HOME if the NDK isn't under
# $ANDROID_HOME/ndk.
# The SDK and JDK default to their Homebrew locations (android-commandlinetools
# and openjdk@17) when not set in the environment.
ANDROID_HOME ?= $(firstword $(wildcard /opt/homebrew/share/android-commandlinetools $(HOME)/Library/Android/sdk))
JAVA_HOME    ?= $(firstword $(wildcard /opt/homebrew/opt/openjdk@17 /usr/local/opt/openjdk@17))
export ANDROID_HOME JAVA_HOME
ifneq ($(JAVA_HOME),)
  export PATH := $(JAVA_HOME)/bin:$(PATH)
endif
ANDROID_AAR   = android/app/libs/refconnect.aar
ANDROID_GOBIN = $(CURDIR)/.gobin
GRADLE       ?= $(if $(wildcard android/gradlew),./gradlew,gradle)

android-tools:
	@GOBIN=$(ANDROID_GOBIN) go install golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind

android-aar: android-tools
	@mkdir -p $(dir $(ANDROID_AAR))
	@PATH="$(ANDROID_GOBIN):$$PATH" gomobile bind -target=android/arm64,android/arm,android/amd64 \
		-androidapi 26 -javapkg=io.github.s7r4ng3.refconnect -o $(ANDROID_AAR) ./mobile

# Debug APK at android/app/build/outputs/apk/debug/app-debug.apk.
android: android-aar
	@cd android && $(GRADLE) assembleDebug

# emulate builds the debug APK, boots the emulator (AVD; see android/README.md,
# "Testing without a radio") unless one is running, installs and starts the
# app, then runs the serial bridge to the radio on USB until Ctrl-C (the
# emulator keeps running). BRIDGE_FLAGS passes flags to it, e.g. -v.
AVD          ?= RefConnect_API37
ADB           = $(ANDROID_HOME)/platform-tools/adb
ANDROID_APK   = android/app/build/outputs/apk/debug/app-debug.apk
ANDROID_PKG   = io.github.s7r4ng3.refconnect

emulate: android
	@if ! $(ADB) devices | grep -q '^emulator-'; then \
		echo "Booting the $(AVD) emulator (log: android/build/emulator.log)…"; \
		mkdir -p android/build; \
		perl -MPOSIX -e 'setsid(); exec @ARGV or die "$$!\n"' \
			$(ANDROID_HOME)/emulator/emulator -avd $(AVD) >android/build/emulator.log 2>&1 </dev/null & \
	fi
	@$(ADB) -e wait-for-device
	@until [ "$$($(ADB) -e shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; do sleep 2; done
	@out=$$($(ADB) -e install -r $(ANDROID_APK) 2>&1) || { \
		case "$$out" in *INSTALL_FAILED_UPDATE_INCOMPATIBLE*) \
			echo "The installed app is signed with another key (a release build): reinstalling, which clears its data."; \
			$(ADB) -e uninstall $(ANDROID_PKG) >/dev/null && $(ADB) -e install $(ANDROID_APK) >/dev/null;; \
		*) echo "$$out"; exit 1;; esac; }
	@$(ADB) -e shell am start -n $(ANDROID_PKG)/.MainActivity >/dev/null
	@echo "RefConnect is running. In the app, pick \"Serial bridge 10.0.2.2:5705\" as the radio port."
	@go run ./cmd/serialbridge $(BRIDGE_FLAGS) || \
		echo "No serial bridge: the app runs without a radio. Plug the radio in (Terminal Mode) and run: go run ./cmd/serialbridge"

# Signed bundle for Google Play at
# android/app/build/outputs/bundle/release/app-release.aab. Needs the upload
# key (android/README.md, "Releasing to Google Play"). The versionCode counts
# commits since the version's tag; to upload the same commit again:
# make android-release REFCONNECT_BUILD=1
android-release: android-aar
	@cd android && REFCONNECT_BUILD=$(REFCONNECT_BUILD) $(GRADLE) bundleRelease
	@echo "Built android/app/build/outputs/bundle/release/app-release.aab"

clean:
	@rm -f $(BINARY) $(EXE)
	@rm -f rsrc_windows_amd64.syso
	@rm -rf $(APP)
	@rm -f refconnect*.deb refconnect*.rpm refconnect*.AppImage

test: build
	@rm -f ./refconnect.log
	@./$(BINARY)
	@mv $${HOME}/.config/refconnect/Logs/*.log ./refconnect.log

update:
	@go get -u ./...