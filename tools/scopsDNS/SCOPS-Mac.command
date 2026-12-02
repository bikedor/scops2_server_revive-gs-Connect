#!/bin/sh
# SCOPS window for macOS. Double-click. No Python. Leave this Terminal open while you play.
cd "$(dirname "$0")" || exit 1
os=$(uname -s)
arch=$(uname -m)
case "$os:$arch" in
  Darwin:arm64) bin="$(pwd)/bin/scops-darwin-arm64" ;;
  Darwin:x86_64) bin="$(pwd)/bin/scops-darwin-amd64" ;;
  Linux:*) echo "On Linux, run ./SCOPS-Linux.sh instead."; exit 1 ;;
  *)
    echo "This Mac ($arch) is not one of the builds in this folder."
    printf 'Press Return to close. '
    read -r _
    exit 1
    ;;
esac
if [ ! -f "$bin" ]; then
  echo "Missing $bin"
  echo "Unzip the whole folder and keep the bin folder next to this file."
  printf 'Press Return to close. '
  read -r _
  exit 1
fi
chmod +x "$bin" 2>/dev/null || true
xattr -d com.apple.quarantine "$bin" 2>/dev/null || true
if [ "$(id -u)" -ne 0 ]; then
  echo "SCOPS needs your Mac password so local DNS can use port 53."
  echo "Nothing is shown while you type."
  exec sudo -E "$bin" "$@"
fi
exec "$bin" "$@"
