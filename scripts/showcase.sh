#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

command -v python3 >/dev/null 2>&1 || { echo "Install Python 3 to run the showcase." >&2; exit 1; }
mkdir -p bin
./scripts/go.sh build -o bin/pinocchio ./cmd/pinocchio
exec python3 showcase/server.py "$@"
