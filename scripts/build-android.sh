#!/usr/bin/env bash
# Builds the Android APK: Go engine AAR, web UI, then the Gradle project.
# The result is copied to bin/ssh-tunnel-<version>.apk.
set -euo pipefail
cd "$(dirname "$0")/.."
. scripts/android-env.sh

VERSION="$(sed -n 's/^        versionName = "\(.*\)"/\1/p' android/app/build.gradle.kts)"
rm -rf android/app/src/main/assets
mkdir -p android/app/src/main/assets bin
if [ ! -f ui/dist/index.html ] || ! ls ui/dist/assets >/dev/null 2>&1; then
  (cd ui && npm install && npm run build)
fi
cp -r ui/dist/. android/app/src/main/assets/

./scripts/build-android-engine.sh
(cd android && ./gradlew --no-daemon assembleRelease)
cp android/app/build/outputs/apk/release/app-release.apk "bin/ssh-tunnel-${VERSION}.apk"
echo "wrote bin/ssh-tunnel-${VERSION}.apk"
