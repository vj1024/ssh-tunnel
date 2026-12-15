#!/usr/bin/env bash
# Builds the Go engine into an AAR that the Android app links against.
#
# Needs the Android SDK with an NDK and gomobile; android-env.sh says how the
# tools are found.
#   go install golang.org/x/mobile/cmd/gomobile@latest
set -euo pipefail
cd "$(dirname "$0")/.."
. scripts/android-env.sh

: "${ANDROID_HOME:?set ANDROID_HOME, or put sdk.dir in android/local.properties}"
: "${ANDROID_NDK_HOME:?no NDK found under $ANDROID_HOME/ndk}"
command -v gomobile >/dev/null || { echo "gomobile not found: go install golang.org/x/mobile/cmd/gomobile@latest" >&2; exit 1; }

mkdir -p android/app/libs
# arm64 covers every phone in use; add android/arm for 32 bit devices if needed.
# -s -w drops the symbol tables: panics still print Go stack traces without them.
gomobile bind -ldflags "-s -w" -androidapi 26 -target=android/arm64 -o android/app/libs/engine.aar ./engine/mobile
echo "wrote android/app/libs/engine.aar"
