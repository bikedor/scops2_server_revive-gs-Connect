#!/bin/sh
# SCOPS window for Linux. No Python. Leave this terminal open while you play.
cd "$(dirname "$0")" || exit 1
os=$(uname -s)
arch=$(uname -m)
case "$os:$arch" in
  Linux:x86_64|Linux:amd64) bin="$(pwd)/bin/scops-linux-amd64" ;;
  Linux:aarch64|Linux:arm64) bin="$(pwd)/bin/scops-linux-arm64" ;;
  Darwin:*) echo "On a Mac, open SCOPS-Mac.command instead."; exit 1 ;;
  *)
    echo "This computer ($os $arch) is not one of the Linux builds in this folder."
    echo "On Windows, double-click SCOPS.exe."
    exit 1
    ;;
esac
if [ ! -f "$bin" ]; then
  echo "Missing $bin"
  echo "Unzip the whole folder and keep the bin folder next to this file."
  exit 1
fi
chmod +x "$bin" 2>/dev/null || true
if [ "$(id -u)" -ne 0 ]; then
  if ! command -v sudo >/dev/null 2>&1; then
    echo "Local DNS needs port 53. Run this with sudo, or install sudo."
    exit 1
  fi
  echo "SCOPS needs your password so local DNS can use port 53."
  echo "Nothing is shown while you type."
  exec sudo -E "$bin" "$@"
fi
exec "$bin" "$@"
