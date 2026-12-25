#!/usr/bin/env bash
# Builds TrickCast-Mac.zip, an app for both kinds of Mac. For a published build it needs GITHUB_RUN_NUMBER. Signed only for itself, so macOS asks before the first opening.
set -euo pipefail
cd "$(dirname "$0")/.."
app=build-mac/TrickCast.app
rm -rf build-mac && mkdir -p $app/Contents/MacOS $app/Contents/Resources
export MACOSX_DEPLOYMENT_TARGET=13.0
for arch in arm64 amd64; do
  (cd engine && CGO_ENABLED=1 GOOS=darwin GOARCH=$arch go build -trimpath -tags no_gstreamer -ldflags "-s -w -X main.buildNumber=${GITHUB_RUN_NUMBER:-}" -o ../build-mac/$arch ./cmd/trickcast-desktop)
done
lipo -create -output $app/Contents/MacOS/TrickCast build-mac/arm64 build-mac/amd64
set=build-mac/TrickCast.iconset; mkdir $set
for size in 16 32 128 256 512; do
  sips -z $size $size ios/Assets.xcassets/AppIcon.appiconset/icon.png --out $set/icon_${size}x$size.png > /dev/null
  sips -z $((size * 2)) $((size * 2)) ios/Assets.xcassets/AppIcon.appiconset/icon.png --out $set/icon_${size}x$size@2x.png > /dev/null
done
iconutil -c icns -o $app/Contents/Resources/TrickCast.icns $set
cat > $app/Contents/Info.plist <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>TrickCast</string><key>CFBundleIdentifier</key><string>app.trickcast.desktop</string>
<key>CFBundleExecutable</key><string>TrickCast</string><key>CFBundleIconFile</key><string>TrickCast</string>
<key>CFBundlePackageType</key><string>APPL</string><key>CFBundleShortVersionString</key><string>1.0.${GITHUB_RUN_NUMBER:-0}</string>
<key>CFBundleVersion</key><string>${GITHUB_RUN_NUMBER:-1}</string><key>LSMinimumSystemVersion</key><string>13.0</string><key>LSUIElement</key><true/>
<key>NSLocalNetworkUsageDescription</key><string>TrickCast finds and controls the TVs on your network.</string>
</dict></plist>
P
codesign --force --sign - $app
ditto -c -k --keepParent $app TrickCast-Mac.zip
