#!/usr/bin/env bash
# cine-graph-sync.sh — Managed by bdkaizer/cine-harness2go (internal/v3drive)
#
# Build or refresh a unified, zero-Docker, cross-repo local SQLite SpannerCG
# code graph across all 7 cine-family repositories on LG Gram.
#
# Lives cleanly at ~/.local/share/cine-graph-all/.spannercg/spannercg.db:
#   - Never modifies any live checkout under ~/cine/ (zero git status impact)
#   - Never touches or requires Docker / Spanner Omni (isolates XDG_CONFIG_HOME
#     and unsets SPANNERCG_SPANNER_* during indexing so Omni stays untouched)
#   - Auto-applies pre-built <repo>.scip indexes from cine-scip.tar.xz for
#     1.0-confidence compiler-exact cross-repo edges (cine-domain -> staged-tools,
#     staged, cine-fx, etc.)
#   - Query via MCP: spannercg_explore(projectPath: "/home/wdk/.local/share/cine-graph-all", query: "...")
#   - Query via CLI: spannercg explore -p ~/.local/share/cine-graph-all "What calls StageSpot?"
#
# Usage:
#   cine-graph-sync [options]
#
# Options:
#   --repos-dir PATH    Parent dir holding live cine repos (default: $HOME/cine)
#   --bundle PATH       Optional cine-workspace.tar.gz to index instead of live checkouts
#   --scip-tar PATH     Path to cine-scip.tar.xz (auto-detects ~/gdrive/gem/git/in/cine-scip.tar.xz)
#   --no-scip           Build syntax-only graph without applying .scip indexes
#   --repos LIST        Comma-separated repo list (default: all 7 cine-family repos)
#   --graph-dir PATH    Unified shadow workspace dir (default: $HOME/.local/share/cine-graph-all)
#   --refresh           Incremental sync instead of full rebuild when DB exists
#   -h, --help          Show this help

set -euo pipefail

# Discover Node/Go toolchains across standard user/system install roots without hardcoding one Node patch version.
for _nvm_bin in "${HOME}/.nvm/versions/node"/v22.*/bin "${HOME}/.nvm/versions/node"/v*/bin; do
  if [[ -d "$_nvm_bin" ]]; then
    export PATH="${_nvm_bin}:${PATH}"
  fi
done
unset _nvm_bin
export PATH="${HOME}/go/bin:/usr/local/go/bin:${HOME}/.local/bin:${PATH}"

REPOS_DIR="${REPOS_DIR:-$HOME/cine}"
GRAPH_DIR="${GRAPH_DIR:-$HOME/.local/share/cine-graph-all}"
BUNDLE_TAR="${BUNDLE_TAR:-}"
SCIP_TAR="${SCIP_TAR:-}"
USE_SCIP=1
REFRESH=0
REPOS_CSV="${REPOS_CSV:-cine-dock,cine-domain,cine-fx,cine-harness2go,cine-tools,staged,staged-tools}"

log()  { printf '[cine-graph-sync] %s\n' "$*"; }
warn() { printf '[cine-graph-sync] WARN: %s\n' "$*" >&2; }
die()  { printf '[cine-graph-sync] ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,29p' "$0" | sed 's/^# \{0,1\}//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repos-dir) REPOS_DIR="$2"; shift 2 ;;
    --bundle)    BUNDLE_TAR="$2"; shift 2 ;;
    --scip-tar)  SCIP_TAR="$2"; shift 2 ;;
    --no-scip)   USE_SCIP=0; shift ;;
    --repos)     REPOS_CSV="$2"; shift 2 ;;
    --graph-dir) GRAPH_DIR="$2"; shift 2 ;;
    --refresh)   REFRESH=1; shift ;;
    -h|--help)   usage ;;
    *)           die "Unknown option: $1 (use --help)" ;;
  esac
done

for bin in git tar node spannercg; do
  command -v "$bin" >/dev/null 2>&1 || die "Missing required tool: $bin"
done

# Auto-detect cine-scip.tar.xz when --scip-tar not specified
if [[ "$USE_SCIP" -eq 1 && -z "$SCIP_TAR" ]]; then
  for cand in \
    "$HOME/gdrive/gem/git/in/cine-scip.tar.xz" \
    "/mnt/g/My Drive/gem/git/in/cine-scip.tar.xz"; do
    if [[ -f "$cand" ]]; then
      SCIP_TAR="$cand"
      break
    fi
  done
fi

TMP_STAGE="$(mktemp -d "${TMPDIR:-/tmp}/cine-graph-sync.XXXXXX")"
cleanup() { rm -rf "$TMP_STAGE"; }
trap cleanup EXIT

# Prepare isolated empty XDG_CONFIG_HOME so spannercg runs 100% pure local SQLite
# without touching or reading any Docker/Omni or Cloud Spanner global config.
EMPTY_XDG="$TMP_STAGE/empty-xdg"
mkdir -p "$EMPTY_XDG"

# Optional SCIP extraction
SCIP_DIR=""
if [[ "$USE_SCIP" -eq 1 && -n "$SCIP_TAR" && -f "$SCIP_TAR" ]]; then
  SCIP_DIR="$TMP_STAGE/scip"
  mkdir -p "$SCIP_DIR"
  tar -xf "$SCIP_TAR" -C "$SCIP_DIR"
  log "Loaded SCIP archive: ${SCIP_TAR}"
fi

# Optional bundle hydration (when --bundle is passed)
SRC_ROOT="$REPOS_DIR"
if [[ -n "$BUNDLE_TAR" ]]; then
  [[ -f "$BUNDLE_TAR" ]] || die "Bundle archive not found: $BUNDLE_TAR"
  BUNDLE_STAGE="$TMP_STAGE/bundles"
  HYDRATED="$TMP_STAGE/repos"
  mkdir -p "$BUNDLE_STAGE" "$HYDRATED"
  tar -xf "$BUNDLE_TAR" -C "$BUNDLE_STAGE"
  for b in "$BUNDLE_STAGE"/*.bundle; do
    [[ -f "$b" ]] || continue
    rname="$(basename "$b" .bundle)"
    git clone -q "$b" "$HYDRATED/$rname"
  done
  SRC_ROOT="$HYDRATED"
  log "Hydrated repos from bundle: ${BUNDLE_TAR}"
fi

if [[ "$REFRESH" -eq 0 || ! -d "$GRAPH_DIR/.spannercg" ]]; then
  rm -rf "$GRAPH_DIR"
  mkdir -p "$GRAPH_DIR"
fi

IFS=',' read -ra WANTED_REPOS <<< "$REPOS_CSV"
SCIP_ARGS=()
INCLUDED=()

for raw_name in "${WANTED_REPOS[@]}"; do
  rname="$(printf '%s' "$raw_name" | tr -d '[:space:]')"
  [[ -n "$rname" ]] || continue
  src="$SRC_ROOT/$rname"
  if [[ ! -d "$src" ]]; then
    warn "Skipping missing repo: $src"
    continue
  fi

  dst="$GRAPH_DIR/$rname"
  rm -rf "$dst"
  mkdir -p "$dst"

  # Copy clean project tree (excluding heavy/generated/git-internal paths)
  if command -v rsync >/dev/null 2>&1; then
    rsync -a \
      --exclude='.git' \
      --exclude='.spannercg' \
      --exclude='spannercg.json' \
      --exclude='runs/' \
      --exclude='workloads/' \
      --exclude='spec/quint/traces/' \
      --exclude='spec/lean/.lake/' \
      --exclude='node_modules/' \
      --exclude='vendor/' \
      --exclude='h2go' \
      --exclude='charness2go' \
      --exclude='*.test' \
      "$src/" "$dst/"
  else
    tar -C "$src" \
      --exclude='.git' \
      --exclude='.spannercg' \
      --exclude='spannercg.json' \
      --exclude='runs' \
      --exclude='workloads' \
      --exclude='spec/quint/traces' \
      --exclude='spec/lean/.lake' \
      --exclude='node_modules' \
      --exclude='vendor' \
      --exclude='h2go' \
      --exclude='charness2go' \
      --exclude='*.test' \
      -cf - . | tar -C "$dst" -xf -
  fi

  INCLUDED+=("$rname")
  if [[ -n "$SCIP_DIR" && -f "$SCIP_DIR/${rname}.scip" ]]; then
    SCIP_ARGS+=(--scip "$SCIP_DIR/${rname}.scip")
  fi
done

[[ ${#INCLUDED[@]} -gt 0 ]] || die "No repositories found under $SRC_ROOT"
SCIP_COUNT=$(( ${#SCIP_ARGS[@]} / 2 ))
log "Staged ${#INCLUDED[@]} repos into ${GRAPH_DIR}: ${INCLUDED[*]} (${SCIP_COUNT} SCIP files)"

START_NS="$(date +%s%N)"

pushd "$GRAPH_DIR" >/dev/null
if [[ ! -d ".git" ]]; then
  git init -q -b main
  git config user.name "cine-graph-sync"
  git config user.email "cine-graph-sync@local"
fi
git add -A
git commit -q --allow-empty -m "cine-all snapshot $(date -u +%Y-%m-%dT%H:%M:%SZ)"

# Run spannercg in 100% pure local SQLite mode (zero Omni/Cloud contact)
run_local_spannercg() {
  env \
    -u SPANNERCG_SPANNER_BACKEND \
    -u SPANNERCG_SPANNER_ENDPOINT \
    -u SPANNERCG_SPANNER_PROJECT \
    -u SPANNERCG_SPANNER_INSTANCE \
    -u SPANNERCG_REGISTRY_DATABASE \
    -u SPANNERCG_REGISTRY_REPO_ID \
    XDG_CONFIG_HOME="$EMPTY_XDG" \
    spannercg "$@"
}

if [[ "$REFRESH" -eq 1 && -d ".spannercg" ]]; then
  log "Running incremental local SQLite sync..."
  run_local_spannercg sync "${SCIP_ARGS[@]}" || run_local_spannercg index "${SCIP_ARGS[@]}"
else
  log "Running fresh local SQLite index..."
  run_local_spannercg index "${SCIP_ARGS[@]}"
fi
popd >/dev/null

END_NS="$(date +%s%N)"
ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
DB_SIZE="$(du -sh "$GRAPH_DIR/.spannercg" 2>/dev/null | awk '{print $1}')"

log "Done in ${ELAPSED_MS}ms (SQLite index: ${DB_SIZE} at ${GRAPH_DIR}/.spannercg)."
log "Query CLI: spannercg explore -p \"${GRAPH_DIR}\" \"What calls StageSpot?\""
log "Query MCP: spannercg_explore(projectPath: \"${GRAPH_DIR}\", query: \"What calls StageSpot?\")"
