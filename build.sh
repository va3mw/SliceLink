#!/bin/sh
# Builds build/bin/SliceLink.exe.
set -e
cd "$(dirname "$0")"
id=
if [ -f build.local ]; then id=$(tr -d '\r\n ' < build.local); fi
wails build -trimpath -ldflags "-X main.appID=$id"
