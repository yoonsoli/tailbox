#!/bin/bash
DEFAULT_ICON=8-saturn # an icon-<variant>.svg name in brand/v5: the app icon until the user picks one, and every web icon
#   VERSION=0.1.0     version stamped into the engine and Info.plist
#   SKIP_WEB=1        reuse core/webdist
#   SKIP_GO=1         reuse the engine binaries in dist/build and skip the Windows zips
#   STUB_ENGINE=1     package macos/dev/stub-engine.py as the engine (implies SKIP_WEB and SKIP_GO)
#   DEBUG=1           debug Swift build (web inspector enabled)
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
VERSION=${VERSION:-0.1.0}
DIST=$ROOT/dist
B=$DIST/build
APP=$DIST/TailBox.app
LOG=$B/build.log
mkdir -p "$B"
: >"$LOG"

# Not `if "$@"`: bash ignores `set -e` inside a function run as a condition.
# The trap writes to fd 3 because it fires while the failing stage's output still goes to the log.
exec 3>&1
CURRENT=setup
trap 'rc=$?; if ((rc)); then { echo "FAIL  $CURRENT (exit $rc), see $LOG:"; tail -n 30 "$LOG"; } >&3; fi' EXIT
step() {
  local name=$1 t=$SECONDS
  shift
  CURRENT=$name
  "$@" >>"$LOG" 2>&1
  echo "ok    $name ($((SECONDS - t))s)"
}

if [[ -n ${STUB_ENGINE:-} ]]; then SKIP_WEB=1 SKIP_GO=1; fi

web() {
  cd "$ROOT/web"
  if [[ -f package-lock.json ]]; then npm ci; else npm install; fi
  npm run build
  find "$ROOT/core/webdist" -mindepth 1 ! -name embed.go -delete
  cp -R dist/. "$ROOT/core/webdist/"
}

go_one() {
  (cd "$ROOT/core" && CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" -o "$B/tailbox-$1-$2" ./cmd/tailbox)
}

engine() {
  go_one darwin amd64
  go_one darwin arm64
  go_one linux amd64
  go_one linux arm64
  lipo -create -output "$B/tailbox-darwin-universal" "$B/tailbox-darwin-amd64" "$B/tailbox-darwin-arm64"
}

# TailBox.exe (GUI, no arguments starts the tray app) and tailbox-cli.exe (console)
# from the same source, both with the app icon and manifest, plus the SSH helpers for Linux and macOS servers.
windows() {
  local arch dir cpu
  for arch in amd64 arm64; do
    dir=$B/windows-$arch
    rm -rf "$dir" "$DIST/TailBox-windows-$arch.zip"
    mkdir -p "$dir/remote"
    (cd "$ROOT/core/cmd/tailbox" && go run github.com/akavel/rsrc@v0.10.2 -arch "$arch" \
      -ico "$ROOT/windows/TailBox.ico" -manifest "$ROOT/windows/TailBox.exe.manifest" -o "rsrc_windows_$arch.syso")
    (cd "$ROOT/core" &&
      CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags "-H=windowsgui -s -w -X main.version=$VERSION" \
        -o "$dir/TailBox.exe" ./cmd/tailbox &&
      CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
        -o "$dir/tailbox-cli.exe" ./cmd/tailbox)
    cp "$B/tailbox-linux-amd64" "$B/tailbox-linux-arm64" "$B/tailbox-darwin-universal" "$dir/remote/"
    cpu=x86-64
    [[ $arch == arm64 ]] && cpu=Aarch64
    file "$dir/TailBox.exe" | grep -q "PE32+ executable (GUI) $cpu"
    file "$dir/tailbox-cli.exe" | grep -q "PE32+ executable (console) $cpu"
    (cd "$dir" && zip -qrX "$DIST/TailBox-windows-$arch.zip" TailBox.exe tailbox-cli.exe remote)
  done
}

icon() {
  swiftc -O "$ROOT/macos/make-icon.swift" -o "$B/make-icon"
  "$B/make-icon" menubar "$ROOT/brand/v5/glyph.svg" "$B"
  "$B/make-icon" tray "$ROOT/brand/v5/glyph.svg" "$ROOT/core/internal/winshell/icons"
  "$B/make-icon" ico "$ROOT/brand/v5/icon-$DEFAULT_ICON.svg" "$ROOT/windows/TailBox.ico"
  "$B/make-icon" web "$ROOT/brand/v5/icon-$DEFAULT_ICON.svg" "$ROOT/web/public"
  for svg in "$ROOT"/brand/v5/icon-*.svg; do
    local name=${svg##*/icon-}
    name=${name%.svg}
    "$B/make-icon" web "$svg" "$ROOT/web/public/icons/$name"
    rm -rf "$B/AppIcon-$name.iconset"
    "$B/make-icon" iconset "$svg" "$B/AppIcon-$name.iconset"
    iconutil -c icns -o "$B/AppIcon-$name.icns" "$B/AppIcon-$name.iconset"
  done
  # The console only shows icon-192.png per variant.
  rm -f "$ROOT"/web/public/icons/*/{apple-touch-icon,icon-512}.png
  cp "$ROOT/brand/v5/icon-$DEFAULT_ICON.svg" "$ROOT/web/public/favicon.svg"
}

shell() {
  local flags=(-O)
  [[ -n ${DEBUG:-} ]] && flags=(-Onone -g -D DEBUG)
  for arch in x86_64 arm64; do
    swiftc -swift-version 5 "${flags[@]}" -target "$arch-apple-macos13" -sdk "$(xcrun --show-sdk-path)" \
      "$ROOT"/macos/Sources/*.swift -o "$B/TailBox-$arch"
  done
  lipo -create -output "$B/TailBox" "$B/TailBox-x86_64" "$B/TailBox-arm64"
}

assemble() {
  rm -rf "$APP"
  mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
  cp "$B/TailBox" "$APP/Contents/MacOS/TailBox"
  mkdir -p "$APP/Contents/Resources/Icons"
  cp "$B"/AppIcon-*-*.icns "$APP/Contents/Resources/Icons/"
  cp "$ROOT/web/src/ui/icon-palettes.json" "$APP/Contents/Resources/Icons/palettes.json"
  cp "$APP/Contents/Resources/Icons/AppIcon-$DEFAULT_ICON.icns" "$APP/Contents/Resources/AppIcon.icns"
  cp "$B/MenuBar.png" "$B/MenuBar@2x.png" "$APP/Contents/Resources/"
  cp "$ROOT/macos/Info.plist" "$APP/Contents/Info.plist"
  plutil -replace CFBundleShortVersionString -string "$VERSION" "$APP/Contents/Info.plist"
  plutil -replace CFBundleVersion -string "$VERSION" "$APP/Contents/Info.plist"
  plutil -replace TBDefaultIconVariant -string "$DEFAULT_ICON" "$APP/Contents/Info.plist"
  if [[ -n ${STUB_ENGINE:-} ]]; then
    cp "$ROOT/macos/dev/stub-engine.py" "$APP/Contents/Resources/tailbox"
  else
    mkdir -p "$APP/Contents/Resources/remote"
    cp "$B/tailbox-darwin-universal" "$APP/Contents/Resources/tailbox"
    cp "$B/tailbox-linux-amd64" "$B/tailbox-linux-arm64" "$APP/Contents/Resources/remote/"
    ln -s ../tailbox "$APP/Contents/Resources/remote/tailbox-darwin-universal"
  fi
  chmod +x "$APP/Contents/Resources/tailbox"
  xattr -cr "$APP"
}

sign() {
  # Inner Mach-O first (the Linux helpers are sealed as plain resources), then the bundle.
  if [[ -z ${STUB_ENGINE:-} ]]; then codesign --force -s - "$APP/Contents/Resources/tailbox"; fi
  codesign --force --deep -s - "$APP"
}

verify() {
  codesign --verify --deep --strict "$APP"
  [[ $(lipo -archs "$APP/Contents/MacOS/TailBox") == "x86_64 arm64" ]]
  if [[ -z ${STUB_ENGINE:-} ]]; then
    [[ $(lipo -archs "$APP/Contents/Resources/tailbox") == "x86_64 arm64" ]]
    file "$APP/Contents/Resources/remote/tailbox-linux-amd64" | grep -q "ELF 64-bit.*x86-64"
    file "$APP/Contents/Resources/remote/tailbox-linux-arm64" | grep -q "ELF 64-bit.*aarch64"
  fi
}

dmg() {
  rm -rf "$B/dmg" "$DIST/TailBox.dmg"
  mkdir -p "$B/dmg"
  cp -R "$APP" "$B/dmg/"
  ln -s /Applications "$B/dmg/Applications"
  hdiutil create -volname TailBox -srcfolder "$B/dmg" -ov -format UDZO "$DIST/TailBox.dmg"
}

step "icon (brand/v5/*.svg)" icon
if [[ -n ${SKIP_WEB:-} ]]; then echo "skip  web"; else step "web (web/dist -> core/webdist)" web; fi
if [[ -n ${SKIP_GO:-} ]]; then echo "skip  engine"; else step "engine (darwin universal, linux amd64+arm64)" engine; fi
if [[ -n ${SKIP_GO:-} ]]; then echo "skip  windows"; else step "windows $DIST/TailBox-windows-{amd64,arm64}.zip" windows; fi
step "shell (x86_64 + arm64)" shell
step "assemble $APP" assemble
step "sign (ad hoc)" sign
step "verify (codesign, lipo, file)" verify
echo "      shell: $(lipo -archs "$APP/Contents/MacOS/TailBox"), engine: $(lipo -archs "$APP/Contents/Resources/tailbox" 2>/dev/null || echo stub)"
step "dmg $DIST/TailBox.dmg" dmg
