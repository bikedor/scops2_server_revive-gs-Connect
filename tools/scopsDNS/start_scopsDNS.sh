#!/bin/sh
# macOS / Linux. Opens the SCOPS window. No Python.
#   ./start_scopsDNS.sh
#   ./start_scopsDNS.sh --close-firewall
cd "$(dirname "$0")" || exit 1
os=$(uname -s)
if [ "$os" = "Darwin" ]; then
  exec "./SCOPS-Mac.command" "$@"
fi
exec "./SCOPS-Linux.sh" "$@"
