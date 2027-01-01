#!/usr/bin/env bash
# Build h2go, install its binary (~/cine/.bin/h2go), central config
# (~/cine/.config/charness.json), and Workflow v3 CLI shims
# (~/cine/.bin/{gem-pack,gem-export,gem-apply,cine-graph-sync}), and push any
# updated Workflow v3 scripts/skills/docs to Google Drive (~/gdrive/gem/).
#
# Usage:
#   tools/install.sh [--copy] [--bin-dir DIR] [--config-dir DIR] [--gem-root DIR] [--no-gdrive-sync] [--no-shims]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_DIR="${CINE_BIN_DIR:-$HOME/cine/.bin}"
CONFIG_DIR="${CHARNESS_CONFIG_DIR:-$HOME/cine/.config}"
GEM_ROOT="${GEM_DRIVE_ROOT:-$HOME/gdrive/gem}"
COPY_FLAG=()
SYNC_GDRIVE=1
INSTALL_SHIMS=1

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
    --gem-root)
      GEM_ROOT="$2"
      shift 2
      ;;
    --no-gdrive-sync)
      SYNC_GDRIVE=0
      shift
      ;;
    --no-shims)
      INSTALL_SHIMS=0
      shift
      ;;
    -h|--help)
      sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "tools/install.sh: unknown flag: $1" >&2
      exit 2
      ;;
  esac
done

cd "$REPO_ROOT"
echo "[install] building ./h2go ..."
TMP_BIN="${REPO_ROOT}/.h2go.tmp.$$"
trap 'rm -f "$TMP_BIN"' EXIT
GOWORK=off go build -o "$TMP_BIN" ./cmd/h2go
chmod 0755 "$TMP_BIN"
mv -f "$TMP_BIN" "$REPO_ROOT/h2go"
rm -f "$REPO_ROOT/charness2go"

echo "[install] installing config + binary symlinks ..."
"$REPO_ROOT/h2go" config install \
  --src "$REPO_ROOT/charness.json" \
  --dest "$CONFIG_DIR/charness.json" \
  --with-bin \
  --bin-dir "$BIN_DIR" \
  "${COPY_FLAG[@]}"
rm -f "${BIN_DIR}/charness2go"

if [[ "$INSTALL_SHIMS" -eq 1 ]]; then
  mkdir -p "$BIN_DIR"
  install_shim() {
    local name="$1"
    local subcmd="$2"
    local target="${BIN_DIR}/${name}"
    local tmp="${target}.tmp.$$"
    cat > "$tmp" <<EOF
#!/usr/bin/env bash
# Managed by cine-harness2go/tools/install.sh — delegates to h2go gdrive ${subcmd}
exec "${BIN_DIR}/h2go" gdrive ${subcmd} "\$@"
EOF
    chmod 0755 "$tmp"
    mv -f "$tmp" "$target"
    echo "[install] installed v3 shim: ${target} -> h2go gdrive ${subcmd}"
  }
  install_shim "gem-pack" "pack"
  install_shim "gem-export" "export"
  install_shim "gem-apply" "apply"
  install_shim "cine-graph-sync" "graph-sync"
fi

if [[ "$SYNC_GDRIVE" -eq 1 ]]; then
  if [[ -d "$(dirname "$GEM_ROOT")" ]]; then
    echo "[install] syncing Workflow v3 assets & docs -> ${GEM_ROOT} ..."
    "$BIN_DIR/h2go" gdrive sync --gem-root "$GEM_ROOT" --source-repo "$REPO_ROOT"
  else
    echo "[install] skipping Google Drive sync (mount parent $(dirname "$GEM_ROOT") not present)"
  fi
fi

REPOS_PARENT="$(dirname "$REPO_ROOT")"
if [[ -d "$REPOS_PARENT/gosmt-cmplt/.git" || -d "$REPOS_PARENT/goplus-cmplt/.git" ]]; then
  echo "[install] syncing untracked local Workflow v3 overlays for segregated forks ..."
  "$BIN_DIR/h2go" gdrive sync-overlays --repos "$REPOS_PARENT" --source-repo "$REPO_ROOT"
fi

echo "[install] verifying resolution from outside repo ..."
VERIFY_CWD="$(dirname "$REPO_ROOT")"
if [[ ! -d "$VERIFY_CWD" ]]; then
  VERIFY_CWD="/tmp"
fi
(cd "$VERIFY_CWD" && "$BIN_DIR/h2go" config validate --config "$CONFIG_DIR/charness.json")
