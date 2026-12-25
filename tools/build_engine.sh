#!/usr/bin/env bash
# Builds app/libs/engine.aar from /engine. Needs Go, and ANDROID_HOME with an NDK.
set -euo pipefail
cd "$(dirname "$0")/../engine"
export PATH="$PATH:$(go env GOPATH)/bin"
MOBILE=v0.0.0-20261210021432-8278c22f72ca
go install "golang.org/x/mobile/cmd/gomobile@$MOBILE" "golang.org/x/mobile/cmd/gobind@$MOBILE"
go get "golang.org/x/mobile/bind@$MOBILE"
mkdir -p ../app/libs
# 16 KB pages: newer Android phones refuse libraries aligned to 4 KB.
gomobile bind -target=android/arm64,android/arm,android/amd64 -androidapi 26 -tags no_gstreamer \
  -javapkg app.trickcast.engine -trimpath -ldflags "-s -w -extldflags=-Wl,-z,max-page-size=16384" \
  -o ../app/libs/engine.aar ./trickcast ./tvremote
