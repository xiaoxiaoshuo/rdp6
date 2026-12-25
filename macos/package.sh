#!/bin/bash
# Build the Intel Mac controller. The Windows executable is packaged separately.
set -euo pipefail
cd "$(dirname "$0")"
export MACOSX_DEPLOYMENT_TARGET=10.15
target=x86_64-apple-darwin
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-$PWD/target}"
output="$PWD/../dist"
mkdir -p "$output"
stage="$(mktemp -d "$output/rdp6-mac.XXXXXX")"
app="$stage/RDP6.app"
zipfile="$output/RDP6-macOS-10.15-Intel.zip"

cargo build --locked --release --target "$target" --bin rdp6-mac
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
install -m 755 "$CARGO_TARGET_DIR/$target/release/rdp6-mac" "$app/Contents/MacOS/RDP6"
install -m 644 Info.plist "$app/Contents/Info.plist"
install -m 644 RDP6.icns "$app/Contents/Resources/RDP6.icns"
install -m 644 README-zh.txt THIRD-PARTY-NOTICES.txt "$stage/"
install -m 644 THIRD-PARTY-NOTICES.txt "$app/Contents/Resources/"
plutil -lint "$app/Contents/Info.plist"
codesign --force --sign - --timestamp=none "$app"
codesign --verify --strict --verbose=2 "$app"
file "$app/Contents/MacOS/RDP6"
otool -L "$app/Contents/MacOS/RDP6"
xcrun vtool -show-build "$app/Contents/MacOS/RDP6"
# Start with a new archive so old files can never survive a rebuild.
(
  cd "$stage"
  /usr/bin/zip -X -q -r package.zip RDP6.app README-zh.txt THIRD-PARTY-NOTICES.txt
)
python3 verify.py "$stage/package.zip"
mv "$stage/package.zip" "$zipfile"
printf 'Package ready at %s\n' "$zipfile"
