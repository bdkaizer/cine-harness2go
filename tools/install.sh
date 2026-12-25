#!/usr/bin/env bash
# Build charness2go and install its binary (~/.cine/.bin/charness2go) and
# central config (~/cine/.config/charness.json) for use from any directory.
#
# Usage:
#   tools/install.sh [--copy] [--bin-dir DIR] [--config-dir DIR]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_DIR="${CINE_BIN_DIR:-$HOME/cine/.bin}"
CONFIG_DIR="${CHARNESS_CONFIG_DIR:-$HOME/cine/.config}"
COPY_FLAG=()

while [[ $# -gt 0 ]]; do
  case "$1" in
    --copy)
      COPY_FLAG=(--copy)
      shift
      ;;
    --bin-dir)
      BIN_DIR="$2"
      shift 2
      ;;
    --config-dir)
      CONFIG_DIR="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '2,7p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "tools/install.sh: unknown flag: $1" >&2
      exit 2
      ;;
  esac
done

cd "$REPO_ROOT"
echo "[install] building ./charness2go ..."
GOWORK=off go build -o "$REPO_ROOT/charness2go" ./cmd/charness2go

echo "[install] installing config + binary symlinks ..."
"$REPO_ROOT/charness2go" config install \
  --src "$REPO_ROOT/charness.json" \
  --dest "$CONFIG_DIR/charness.json" \
  --with-bin \
  --bin-dir "$BIN_DIR" \
  "${COPY_FLAG[@]}"

echo "[install] verifying resolution from outside repo ..."
(cd "$HOME/cine" && "$BIN_DIR/charness2go" config validate)
