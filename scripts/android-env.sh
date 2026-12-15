#!/usr/bin/env bash
# Sets up what the Android build scripts need. Values already exported win;
# otherwise they come from android/local.properties (not committed), where the
# SDK location is written the standard way and the JDK location next to it:
#   sdk.dir=D\:\\android-toolchain\\android-sdk
#   java.home=D\:\\android-toolchain\\jdk\\jdk-21.0.13.1+2
# Sourced by the other scripts, with the repository root as working directory.

prop() {
  [ -f android/local.properties ] || return 0
  # Property files escape ":" as "\:" and a backslash as "\\" (Android Studio
  # writes Windows paths that way); the scripts want plain slashes.
  sed -n "s/^$1=//p" android/local.properties | tr -d '\r' | head -n 1 | sed -e 's|\\\\|/|g' -e 's|\\:|:|g'
}

if [ -z "${ANDROID_HOME:-}" ]; then
  ANDROID_HOME="$(prop sdk.dir)"
fi
export ANDROID_HOME

if [ -n "$ANDROID_HOME" ] && [ -z "${ANDROID_NDK_HOME:-}" ] && [ -d "$ANDROID_HOME/ndk" ]; then
  # The newest NDK that is installed.
  ANDROID_NDK_HOME="$(ls -d "$ANDROID_HOME"/ndk/* | sort -V | tail -n 1)"
  export ANDROID_NDK_HOME
fi

if [ -z "${JAVA_HOME:-}" ]; then
  JAVA_HOME="$(prop java.home)"
fi
export JAVA_HOME

if [ -n "$JAVA_HOME" ]; then
  # gradlew is a shell script and needs a path bash understands.
  JAVA_HOME="$(cygpath -u "$JAVA_HOME" 2>/dev/null || printf '%s' "$JAVA_HOME")"
  export JAVA_HOME
  if [ -x "$JAVA_HOME/bin/java.exe" ] || [ -x "$JAVA_HOME/bin/java" ]; then
    export PATH="$JAVA_HOME/bin:$PATH"
  fi
fi
# gomobile and gobind are installed with "go install".
command -v gomobile >/dev/null 2>&1 || export PATH="$(go env GOPATH)/bin:$PATH"
