#!/usr/bin/env bash
# Builds TrickCast-iPhone.ipa, unsigned: whoever installs it signs it with their own Apple ID (Sideloadly, AltStore).
# Needs a Mac with Xcode, Go and XcodeGen.
set -euo pipefail
cd "$(dirname "$0")/../engine"
export PATH="$PATH:$(go env GOPATH)/bin"
MOBILE=v0.0.0-20261210021432-8278c22f72ca
go install "golang.org/x/mobile/cmd/gomobile@$MOBILE" "golang.org/x/mobile/cmd/gobind@$MOBILE"
go get "golang.org/x/mobile/bind@$MOBILE"
gomobile bind -target=ios,iossimulator -iosversion 15.0 -tags no_gstreamer -trimpath -ldflags "-s -w" -o ../ios/TrickEngine.xcframework ./trickcast ./tvremote
cd ../ios
xcodegen generate
xcodebuild -project TrickCast.xcodeproj -target TrickCast -configuration Release -sdk iphoneos SYMROOT="$PWD/build" \
  CODE_SIGNING_ALLOWED=NO CURRENT_PROJECT_VERSION="${GITHUB_RUN_NUMBER:-1}" MARKETING_VERSION="1.0.${GITHUB_RUN_NUMBER:-0}" -quiet
rm -rf build/Payload && mkdir build/Payload && cp -R build/Release-iphoneos/TrickCast.app build/Payload/
(cd build && zip -qry ../../TrickCast-iPhone.ipa Payload)
