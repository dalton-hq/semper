#!/usr/bin/env bash
# Builds Semper.app and Semper.dmg for macOS from the local Electron runtime, with
# macOS's own tools: no packaging dependency to download (DECISIONS 053).
# Run from the repo root through `make desktop-app`. Signing and notarizing are
# tools/release/macsign.py, set by environment variables only (DECISIONS 143).
set -euo pipefail
cd "$(dirname "$0")/.."            # apps/desktop
ROOT=../..
OUT=out
APP="$OUT/Semper.app"
VERSION="${SEMPER_VERSION:-0.1.0-dev}"

rm -rf "$APP" "$OUT/Semper.dmg" "$OUT"/Semper-*-mac-arm64.zip* "$OUT/latest-mac.yml"
mkdir -p "$OUT"
ditto node_modules/electron/dist/Electron.app "$APP"

# Name the executable and its helpers after the app, as Electron packagers do:
# Electron finds its helpers by the main executable's name, and treats an app
# whose executable is still called "Electron" as a development run.
mv "$APP/Contents/MacOS/Electron" "$APP/Contents/MacOS/Semper"
for helper in "$APP/Contents/Frameworks/Electron Helper"*.app; do
  name=$(basename "$helper" .app)              # Electron Helper (GPU)
  new="${name/Electron/Semper}"                   # Semper Helper (GPU)
  mv "$helper/Contents/MacOS/$name" "$helper/Contents/MacOS/$new"
  plutil -replace CFBundleExecutable -string "$new" "$helper/Contents/Info.plist"
  plutil -replace CFBundleName -string "$new" "$helper/Contents/Info.plist"
  suffix=$(echo "${name#Electron Helper}" | tr -d ' ()' | tr 'A-Z' 'a-z')
  plutil -replace CFBundleIdentifier -string "ai.daltonhq.semper.helper${suffix:+.$suffix}" "$helper/Contents/Info.plist"
  mv "$helper" "$APP/Contents/Frameworks/$new.app"
done

RES="$APP/Contents/Resources"
rm -f "$RES/default_app.asar" "$RES/electron.icns"
mkdir -p "$RES/app" "$RES/bin"
cp -R dist "$RES/app/dist"
cp -R assets "$RES/app/assets"
cat > "$RES/app/package.json" <<JSON
{ "name": "semper", "productName": "Semper", "version": "$VERSION", "main": "dist/main.js" }
JSON
# What updates the app from inside it, and where its releases are (DECISIONS 406).
# electron-builder writes the same file for Windows and Linux, from its publish settings.
"${PNPM:-pnpm}" exec node scripts/runtime-deps.mjs "$RES/app/node_modules"
cat > "$RES/app-update.yml" <<YML
provider: github
owner: dalton-hq
repo: semper
updaterCacheDirName: semper-desktop-updater
YML
# The release daemon from make desktop-app: no dev guardrail (DECISIONS 054).
cp "$ROOT/bin/release/semper" "$RES/bin/semper"
cp build/semper.icns "$RES/semper.icns"
# The licenses (DECISIONS 161): Semper's, the third-party file, and Electron's
# and Chromium's, which sit beside Electron.app in its runtime, outside the
# bundle. electron-builder moves them to Contents/Resources the same way.
cp "$ROOT/LICENSE" "$ROOT/NOTICE" "$ROOT/internal/licenses/THIRD_PARTY_LICENSES.txt" "$RES/"
cp node_modules/electron/dist/LICENSE "$RES/LICENSE.electron.txt"
cp node_modules/electron/dist/LICENSES.chromium.html "$RES/LICENSES.chromium.html"

PLIST="$APP/Contents/Info.plist"
plutil -replace CFBundleExecutable -string "Semper" "$PLIST"
plutil -replace CFBundleName -string "Semper" "$PLIST"
plutil -replace CFBundleDisplayName -string "Semper" "$PLIST"
plutil -replace CFBundleIdentifier -string "ai.daltonhq.semper" "$PLIST"
plutil -replace CFBundleIconFile -string "semper.icns" "$PLIST"
plutil -replace CFBundleShortVersionString -string "$VERSION" "$PLIST"
plutil -replace CFBundleVersion -string "$VERSION" "$PLIST"
plutil -replace LSApplicationCategoryType -string "public.app-category.productivity" "$PLIST"
plutil -replace NSHumanReadableCopyright -string "Semper by Dalton AI. Apache License 2.0." "$PLIST"

# scripts/check-update.py signs copies of its own.
if [ "${1:-}" = "--assemble" ]; then
  echo "Put together $APP ($VERSION), not signed."
  exit 0
fi

# Sign, make the DMG, and notarize (DECISIONS 143, 144). With a Developer ID
# (SEMPER_MAC_SIGN_IDENTITY, or the one in the keychain): every piece inside out
# with the hardened runtime, notarized when SEMPER_NOTARY_* is set. Without one:
# ad hoc, as before, which runs on this Mac only. See docs/RELEASING.md.
# Arguments go to macsign.py: --check is scripts/check-signing.sh.
"${PYTHON:-python3}" "$ROOT/tools/release/macsign.py" "$APP" "$OUT/Semper.dmg" --entitlements build/entitlements.mac.plist "$@"
echo "Built $APP and $OUT/Semper.dmg ($VERSION)"

# A release also carries what an installed Semper updates from: the app as a zip,
# signed and stapled as above, its parts, and the list that names it.
if [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] && [ "$#" -eq 0 ]; then
  ZIP="$OUT/Semper-$VERSION-mac-arm64.zip"
  ditto -c -k --sequesterRsrc --keepParent "$APP" "$ZIP"
  "${PNPM:-pnpm}" exec node scripts/mac-feed.mjs "$ZIP" "$VERSION"
fi
