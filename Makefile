# Semper. `make check` must be green before every commit.

GO       ?= go
PNPM     ?= pnpm
PYTHON   ?= python3
NODE     ?= node
BIN      := bin
TOOLBIN  := $(BIN)/tools

# Exactly the Go in go.mod. An older or newer installed Go fetches it into the
# module cache, never system-wide (DECISIONS 072).
export GOTOOLCHAIN := go$(shell sed -n 's/^go //p' go.mod)

VERSION  ?= $(shell git describe --tags --exact-match 2>/dev/null || echo dev)
COMMIT   ?= $(shell git describe --always --dirty --exclude '*' 2>/dev/null)
LDFLAGS  := -s -w \
	-X github.com/dalton-hq/semper/internal/cli.version=$(VERSION) \
	-X github.com/dalton-hq/semper/internal/cli.commit=$(COMMIT)

# Pinned dev tools (DECISIONS 020).
WEB_DEPS    := web/node_modules/.modules.yaml
DESKTOP_DEPS := apps/desktop/node_modules/.modules.yaml
BUF         := web/node_modules/.bin/buf
STATICCHECK := $(TOOLBIN)/staticcheck
GEN_GO      := $(TOOLBIN)/protoc-gen-go
GEN_CONNECT := $(TOOLBIN)/protoc-gen-connect-go

empty :=
space := $(empty) $(empty)
comma := ,

GO_FILES = $(shell find . -name '*.go' -not -path './.*' -not -path './web/*' -not -path './bin/*')

.PHONY: android-debug brand brand-test social-preview readme-pictures rename rename-check rename-test release release-mac release-test release-day site-check desktop desktop-app desktop-sign-check desktop-update-check desktop-dist desktop-typecheck desktop-test all build test lint fmt fmt-check proto web web-typecheck web-build web-test dev check check-rest clean tools notices notices-check lab lab-test lab-show lab-down

all: check

## build: the semper binary with the web app embedded
build: web-build
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/semper ./cmd/semper

## test: Go tests with the race detector. CI runs them in parts: GO_PACKAGES and GO_TESTS
## (-run or -skip) pick one. The limit is for GitHub's small machines, not for yours.
GO_PACKAGES ?= ./...
GO_TESTS    ?=
test:
	$(GO) test -race -timeout 25m $(GO_TESTS) $(GO_PACKAGES)

## lint: go vet (here and for Windows, which make release ships) and staticcheck
lint: $(STATICCHECK)
	$(GO) vet ./...
	GOOS=windows $(GO) vet ./...
	$(STATICCHECK) ./...

## fmt: format Go code in place
fmt:
	gofmt -w $(GO_FILES)

## fmt-check: fail if any Go file is not formatted
fmt-check:
	@out="$$(gofmt -l $(GO_FILES))"; if [ -n "$$out" ]; then echo "Not formatted, run make fmt:"; echo "$$out"; exit 1; fi

## proto: lint the API contract and regenerate Go and TypeScript code
proto: $(WEB_DEPS) $(GEN_GO) $(GEN_CONNECT)
	$(BUF) lint
	$(BUF) generate

## web: typecheck and build the web app
web: web-typecheck web-build

web-typecheck: $(WEB_DEPS)
	cd web && $(PNPM) run typecheck

web-build: $(WEB_DEPS)
	cd web && $(PNPM) run build

## web-test: the web app's unit tests (Vitest)
web-test: $(WEB_DEPS)
	cd web && $(PNPM) test

$(WEB_DEPS): web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml
	cd web && $(PNPM) install --frozen-lockfile
	@touch $@

## dev: the daemon in dev mode with Vite on 5173 (needs `semper serve`, from T1.7)
dev: $(WEB_DEPS)
	cd web && $(PNPM) run dev & \
	$(GO) run ./cmd/semper serve --provider mock --scenario demo --dev; \
	kill %1 2>/dev/null || true

## lab: a local stand-in for every outside party (Pebble, the relay from deploy/relay,
## GreenMail) and a scratch Semper in lab mode, home ~/.semper-lab, ports 17724 to 17727
## (docs/LAB.md, DECISIONS 235 to 238). Needs Docker. Never the real Semper's home or ports.
lab: build
	$(GO) build -o $(BIN)/semper-lab ./cmd/semper-lab
	$(BIN)/semper-lab up -semper $(BIN)/semper

## lab-test: the end-to-end script against the lab, one pass, fail or skip line a step
lab-test:
	$(GO) build -o $(BIN)/semper-lab ./cmd/semper-lab
	$(BIN)/semper-lab test

## lab-show: the lab with every platform's stand-in on, and the pulse that keeps them working
## and asking; opens the lab's Semper signed in (NO_OPEN=1 leaves the browser closed)
lab-show: build
	$(GO) build -o $(BIN)/semper-lab ./cmd/semper-lab
	$(BIN)/semper-lab show -semper $(BIN)/semper $(if $(NO_OPEN),-no-open)

## lab-down: stop the lab, remove its containers, its home and its keychain items
lab-down:
	$(GO) build -o $(BIN)/semper-lab ./cmd/semper-lab
	$(BIN)/semper-lab down

## check: everything CI runs. The web app is built before the Go tests, so
## internal/web's tests read this tree's build, never a stale one.
check: fmt-check proto lint web test web-test desktop-typecheck desktop-test notices-check rename-test release-test site-check brand-test

## check-rest: check without the Go tests, which CI runs beside it in parts (.github/workflows/ci.yml)
check-rest: fmt-check proto lint web web-test desktop-typecheck desktop-test notices-check rename-test release-test site-check brand-test

## release: semper for each platform with the web app inside, as release builds,
## archived with SHA-256 checksums in dist/ (tools/release, DECISIONS 073).
## Stops when THIRD_PARTY_LICENSES.txt is stale, which needs the desktop deps (Electron).
release: web-build $(DESKTOP_DEPS)
	$(PYTHON) tools/release/release.py build --go $(GO)

## notices: write internal/licenses/THIRD_PARTY_LICENSES.txt, the licenses of the code
## from others that ships in Semper, from the Go modules and the installed npm packages
## (tools/release/notices.py, DECISIONS 161). Run it after a dependency changes, then commit.
notices: $(WEB_DEPS) $(DESKTOP_DEPS)
	$(PYTHON) tools/release/notices.py --go $(GO)

## notices-check: fail when THIRD_PARTY_LICENSES.txt is not what make notices writes
notices-check: $(WEB_DEPS) $(DESKTOP_DEPS)
	$(PYTHON) tools/release/notices.py --check --go $(GO)

## release-test: the release script's tests, and install.sh's, which installs, updates and
## refuses against a stand-in for GitHub in a temporary folder (Python 3, standard library only)
release-test:
	$(PYTHON) -m unittest discover -s tools/release -p 'test_*.py'

## desktop: build the daemon and run the desktop app (attaches to a running Semper)
$(DESKTOP_DEPS): apps/desktop/package.json apps/desktop/pnpm-lock.yaml
	cd apps/desktop && $(PNPM) install --frozen-lockfile
	@touch $@

desktop: build $(DESKTOP_DEPS)
	cd apps/desktop && env -u ELECTRON_RUN_AS_NODE $(PNPM) start

# The release version from git: 0.1.0 on a clean v0.1.0 tag (tools/release, DECISIONS 073).
RELEASE_VERSION = $(shell $(PYTHON) tools/release/release.py version)
# The Mac app's daemon matches its Electron, which is arm64 on Apple silicon
# even when this runs under Rosetta (DECISIONS 075).
MAC_ARCH = $(if $(filter 1,$(shell sysctl -n hw.optional.arm64 2>/dev/null)),arm64,amd64)

## desktop-app: Semper.app and Semper.dmg in apps/desktop/out (macOS), the UI built in.
## Its daemon is a release build: it sends to every agent (DECISIONS 054). bin/semper stays a dev build.
## Signed with a Developer ID and notarized when the environment says how, else ad hoc
## (tools/release/macsign.py, DECISIONS 143; docs/RELEASING.md).
desktop-app: web-build $(DESKTOP_DEPS)
	$(PYTHON) tools/release/release.py daemon darwin/$(MAC_ARCH) $(BIN)/release --go $(GO)
	cd apps/desktop && $(PNPM) exec node node_modules/electron/install.js
	cd apps/desktop && $(PNPM) run build && SEMPER_VERSION=$(RELEASE_VERSION) PYTHON=$(PYTHON) ./scripts/package-mac.sh

## release-mac: the Mac app's files of a release, in dist/mac: run it on the tag, with
## SEMPER_NOTARY_PROFILE set, when CI has no Mac secrets (docs/RELEASING.md, step 8).
release-mac: desktop-app
	$(PYTHON) tools/release/release.py mac dist/mac
	$(PYTHON) tools/release/release.py stable dist/mac --version $(RELEASE_VERSION)

## desktop-sign-check: signs Semper.app with a throwaway self-signed identity in a temporary
## keychain, hardened runtime and all, then opens it in isolation and checks its daemon starts
## (apps/desktop/scripts/check-signing.sh). Proves the signing half without Apple. macOS only.
desktop-sign-check: web-build $(DESKTOP_DEPS)
	$(PYTHON) tools/release/release.py daemon darwin/$(MAC_ARCH) $(BIN)/release --go $(GO)
	cd apps/desktop && $(PNPM) exec node node_modules/electron/install.js
	cd apps/desktop && $(PNPM) run build && SEMPER_VERSION=$(RELEASE_VERSION) PYTHON=$(PYTHON) ./scripts/check-signing.sh

## desktop-update-check: updates a trial Semper.app from a stand-in for GitHub on this computer,
## twice, then refuses a broken and a wrongly signed update (apps/desktop/scripts/check-update.py,
## DECISIONS 406). It never touches the Semper you use. macOS only; needs a Developer ID.
desktop-update-check: web-build $(DESKTOP_DEPS)
	$(PYTHON) tools/release/release.py daemon darwin/$(MAC_ARCH) $(BIN)/release --go $(GO)
	cd apps/desktop && $(PNPM) exec node node_modules/electron/install.js
	cd apps/desktop && $(PNPM) run build && ./scripts/package-mac.sh --assemble
	$(PYTHON) apps/desktop/scripts/check-update.py --go $(GO) $(UPDATE_CHECK)

## desktop-dist: the Windows installer and the Linux AppImage and .deb in apps/desktop/out
## (electron-builder, DECISIONS 075). DESKTOP_DIST picks the targets; CI builds each on its own system.
DESKTOP_DIST ?= win-x64 linux-x64 linux-arm64
desktop-dist: web-build $(DESKTOP_DEPS)
	cd apps/desktop && $(PNPM) run build
	$(PYTHON) tools/release/release.py desktop $(DESKTOP_DIST) --go $(GO) --pnpm $(PNPM)

desktop-typecheck: $(DESKTOP_DEPS)
	cd apps/desktop && $(PNPM) run typecheck

## desktop-test: the desktop shell's unit tests (Node's own test runner)
desktop-test: $(DESKTOP_DEPS)
	cd apps/desktop && $(PNPM) test

## android-debug: the phone app as a debug APK for the emulator or a test phone
## (apps/mobile/README.md, DECISIONS 240): the web app, the Go link core bound by
## gomobile into an .aar, then Gradle. Needs the Android SDK, the NDK below and JDK 21.
ANDROID_HOME     ?= $(HOME)/Library/Android/sdk
ANDROID_NDK      ?= $(ANDROID_HOME)/ndk/29.0.14206865
# JDK 21: Homebrew's openjdk@21 (no sudo), else one macOS knows (-F: no fallback to another version).
ANDROID_JAVA     ?= $(firstword $(wildcard /opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home) $(shell /usr/libexec/java_home -F -v 21 2>/dev/null))
# arm64 runs on Apple silicon's emulator and on phones; add android/amd64 for an Intel emulator.
ANDROID_TARGETS  ?= android/arm64
MOBILE_DEPS      := apps/mobile/node_modules/.modules.yaml
GOMOBILE         := $(TOOLBIN)/gomobile
GOBIND           := $(TOOLBIN)/gobind
SEMPERLINK_AAR   := apps/mobile/android/app/libs/semperlink.aar
ANDROID_APK      := apps/mobile/android/app/build/outputs/apk/debug/app-debug.apk

$(MOBILE_DEPS): apps/mobile/package.json apps/mobile/pnpm-lock.yaml
	cd apps/mobile && $(PNPM) install --frozen-lockfile
	@touch $@

# gomobile and gobind come from apps/mobile/gomobile/go.mod, apart from the daemon's (DECISIONS 240).
# make 3.81 (macOS) has no grouped targets: one rule per tool.
$(GOMOBILE): apps/mobile/gomobile/go.mod apps/mobile/gomobile/go.sum
	cd apps/mobile/gomobile && $(GO) build -o $(CURDIR)/$@ golang.org/x/mobile/cmd/gomobile

$(GOBIND): apps/mobile/gomobile/go.mod apps/mobile/gomobile/go.sum
	cd apps/mobile/gomobile && $(GO) build -o $(CURDIR)/$@ golang.org/x/mobile/cmd/gobind

$(SEMPERLINK_AAR): $(GOMOBILE) $(GOBIND) $(shell find apps/mobile/semperlink internal/link internal/devices internal/push -name '*.go' -not -name '*_test.go')
	mkdir -p $(dir $@)
	cd apps/mobile/gomobile && PATH="$(ANDROID_JAVA)/bin:$(CURDIR)/$(TOOLBIN):$$PATH" JAVA_HOME="$(ANDROID_JAVA)" \
		ANDROID_HOME="$(ANDROID_HOME)" ANDROID_NDK_HOME="$(ANDROID_NDK)" \
		$(CURDIR)/$(GOMOBILE) bind -target $(subst $(space),$(comma),$(strip $(ANDROID_TARGETS))) -androidapi 26 -javapkg com.daltonhq.semper.link \
		-trimpath -ldflags '-s -w' -o $(CURDIR)/$@ github.com/dalton-hq/semper/apps/mobile/semperlink || { rm -f $(CURDIR)/$@; exit 1; }

android-debug: web-build $(MOBILE_DEPS) $(SEMPERLINK_AAR)
	cd apps/mobile && CI=1 $(PNPM) exec cap copy android < /dev/null
	cd apps/mobile/android && JAVA_HOME="$(ANDROID_JAVA)" ANDROID_HOME="$(ANDROID_HOME)" ./gradlew --no-daemon assembleDebug
	@echo "The debug APK: $(ANDROID_APK)"

## brand: draw the logo and the icons (tools/brand; macOS, Python 3, standard library only)
brand:
	python3 tools/brand/draw.py

## brand-test: tests for the logo, the share images and the README's pictures (Python 3, standard library only)
brand-test:
	$(PYTHON) -m unittest discover -s tools/brand -p 'test_*.py'

## social-preview: draw site/assets/og.png, the site's share card (needs Chrome or Chromium)
social-preview:
	$(PYTHON) tools/brand/social_preview.py

## readme-pictures: draw the README's pictures and GitHub's social preview from the made-up demo
## (needs bin/semper from make build, Chrome or Chromium, and ffmpeg)
readme-pictures:
	node tools/launch/readme.mjs

## rename: rename the product everywhere (tools/rename, DECISIONS 070). Run on a clean tree.
rename:
	$(PYTHON) tools/rename/rename.py

## rename-check: what the rename would change, writing nothing
rename-check:
	$(PYTHON) tools/rename/rename.py --check

## site-check: the website's rules and their tests (site/README.md, DECISIONS 106)
site-check:
	$(PYTHON) site/check.py
	$(PYTHON) -m unittest discover -s site -p 'test_*.py'

## release-day: the root README and the website say Semper is released: run it once, when the
## first release is published (docs/RELEASING.md, step 11; site/release_day.py)
release-day:
	$(PYTHON) site/release_day.py

## rename-test: the rename sweep's tests (Python 3, standard library only)
rename-test:
	$(PYTHON) -m unittest discover -s tools/rename -p 'test_*.py'

## tools: build the pinned Go dev tools
tools: $(STATICCHECK) $(GEN_GO) $(GEN_CONNECT)

$(STATICCHECK): tools/go.mod tools/go.sum
	$(GO) build -modfile=tools/go.mod -o $@ honnef.co/go/tools/cmd/staticcheck

$(GEN_GO): go.mod go.sum
	$(GO) build -o $@ google.golang.org/protobuf/cmd/protoc-gen-go

$(GEN_CONNECT): go.mod go.sum
	$(GO) build -o $@ connectrpc.com/connect/cmd/protoc-gen-connect-go

clean:
	rm -rf $(BIN) dist internal/web/dist/app web/node_modules
