#!/usr/bin/env bash
# Builds the Windows tray app and the headless server into bin/.
# Needs Go; the web UI is built first if it is missing (Node 20+).
# The version comes from the VERSION file: raise it before building a
# package that leaves this machine.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="$(tr -d ' \t\r\n' < VERSION)"
if ! [[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "VERSION must be three numbers such as 0.1.1, found '$VERSION'" >&2
  exit 1
fi
mkdir -p bin

if [ ! -f ui/dist/index.html ] || ! ls ui/dist/assets >/dev/null 2>&1; then
  (cd ui && npm install && npm run build)
fi

# Icon, manifest and version info for the executable. The generated object
# file is picked up by go build; it is removed afterwards.
(cd cmd/windows && go run github.com/tc-hib/go-winres@latest make --arch amd64 \
  --file-version "$VERSION.0" --product-version "$VERSION.0")
trap 'rm -f cmd/windows/rsrc_windows_amd64.syso' EXIT

go build -trimpath -ldflags "-H windowsgui -s -w -X main.Version=$VERSION" -o bin/ssh-tunnel.exe ./cmd/windows
go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o bin/sshtunnel-headless.exe ./cmd/sshtunnel
echo "wrote bin/ssh-tunnel.exe bin/sshtunnel-headless.exe (v$VERSION)"
