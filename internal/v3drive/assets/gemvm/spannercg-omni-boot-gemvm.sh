#!/usr/bin/env bash
# spannercg-omni-boot-gemvm.sh — Managed by bdkaizer/cine-harness2go (internal/v3drive)
#
# Gemini Sandbox VM bootstrap for SpannerCG (local SQLite, zero Docker/Omni),
# Go language server MCP (`gopls` + `gopls-mcp` CLI wrapper), `convergence-queue`,
# and `golangci-lint` v2.15.0 — unified into `/tmp/h2go/bin/`.
#
# Designed to run during `connect` (`h2go-connect.md`) after hydrating repositories
# from cine-workspace.tar.gz into the VM.
#
# Features:
#   - Standardizes all GemVM developer binaries in `/tmp/h2go/bin/` (with a
#     backward-compatible `/tmp/cine-bin -> /tmp/h2go/bin` symlink)
#   - Bootstraps Node 22 LTS (linux-x64) + @google-cloud/spannercg into
#     /tmp/spannercg-runtime without sudo (or extracts --runtime-tar if supplied)
#   - Builds a unified cross-repo shadow workspace (/tmp/cine-graph-all) from all
#     hydrated repos (or --bundle), giving true cross-repo blast-radius & call-path
#     queries in one local SQLite graph (~2s for all 7 repos)
#   - Leaves live working checkouts untouched (zero risk to git status / format-patch);
#     in --per-repo mode, adds .spannercg/ and untracked spannercg.json to .git/info/exclude
#   - Auto-applies any <repo>.scip files found in --scip-dir via repeatable --scip
#   - Installs `/tmp/h2go/bin/cg-explore` (and `/tmp/spannercg-runtime/bin/cg-explore`)
#     for one-shot SpannerCG MCP queries from bash
#   - Compiles `/tmp/h2go/bin/convergence-queue` offline from cine-tools.bundle (< 1s)
#   - Installs `/tmp/h2go/bin/golangci-lint` v2.15.0 (verified tarball -> go install fallback)
#   - Installs `/tmp/h2go/bin/h2go` + `/tmp/h2go/bin/h2go-vm`
#     (`h2go vm <status|next|start|export|vocab|impact|plan|backlog|audit>`)
#   - Hydrates private `github.com/bdkaizer/*` modules into GOMODCACHE offline via
#     `go mod edit -json` + in-memory `GIT_CONFIG_COUNT` (zero `~/.gitconfig` mutation)
#   - Parallelizes Stage 1 cold boot (Node/spannercg, golangci-lint, gopls) and
#     short-circuits warm re-runs in <1s via `/tmp/h2go/.boot-stamp` (bypass with `--refresh` or `--force`)
#   - Installs `/tmp/h2go/bin/gopls` + `/tmp/h2go/bin/gopls-mcp` one-shot CLI wrapper over
#     `gopls mcp` (`diag`, `api`, `refs`, `context`, `search`, `rename`, `workspace`, `vulncheck`)
#
# Usage:
#   bash spannercg-omni-boot-gemvm.sh [options]
#
# Examples:
#   # After h2go-connect hydrates repos into $WORKDIR and extracts /tmp/cine-bundles:
#   bash spannercg-omni-boot-gemvm.sh --repos-dir "$WORKDIR" --scip-tar downloads/cine-scip.tar.xz
#
#   # Standalone directly from cine-workspace.tar.gz:
#   bash spannercg-omni-boot-gemvm.sh --bundle downloads/cine-workspace.tar.gz
#
#   # Refresh shadow index after editing files in $WORKDIR:
#   bash spannercg-omni-boot-gemvm.sh --repos-dir "$WORKDIR" --refresh
#
#   # Query the unified cross-repo SpannerCG graph:
#   /tmp/h2go/bin/cg-explore /tmp/cine-graph-all "What calls StageSpot?"
#
#   # Query compiler-exact Go package APIs or live workspace diagnostics via gopls MCP:
#   /tmp/h2go/bin/gopls-mcp api "$WORKDIR/cine-fx" github.com/bdkaizer/cine-domain/pkg/cine
#   /tmp/h2go/bin/gopls-mcp diag "$WORKDIR/cine-fx"
#
#   # Pure-Go GemVM workflow & code/ledger intelligence via h2go-vm:
#   /tmp/h2go/bin/h2go-vm next --in-dir downloads
#   /tmp/h2go/bin/h2go-vm audit "$STAGE_DIR" --base main
#   /tmp/h2go/bin/h2go-vm export "$STAGE_DIR" --branch feat/my-change --title "feat: ..."
#
# Options:
#   --repos-dir PATH              Directory containing hydrated repo folders (e.g., cine-domain/)
#   --bundle PATH                 Path to cine-workspace.tar.gz / .tar.xz (hydrates if needed)
#   --scip-dir PATH               Directory containing pre-built <repo>.scip files
#   --scip-tar PATH               Optional separate archive (e.g., cine-scip.tar.xz) to extract
#   --repos LIST                  Comma-separated subset of repos to include (default: all)
#   --bin-dir PATH                Unified GemVM CLI bin dir (default: /tmp/h2go/bin)
#   --runtime-dir PATH            Runtime install dir (default: /tmp/spannercg-runtime)
#   --runtime-tar PATH            Optional pre-built runtime tarball to extract instead of npm
#   --graph-dir PATH              Unified shadow workspace dir (default: /tmp/cine-graph-all)
#   --per-repo                    Index each repo in-place instead of unified shadow workspace
#   --refresh                     Sync edited files from --repos-dir into shadow graph and re-index
#   --force                       Bypass warm-boot SHA-256 stamp and re-run all bootstrap steps
#   --node-version VER            Pin Node 22 version (default: auto-select latest v22.x)
#   --golangci-lint-version VER   Pin golangci-lint v2 version (default: v2.15.0)
#   --gopls-version VER           Pin gopls version (default: v0.25.0)
#   --skip-golangci-lint          Skip installing golangci-lint into /tmp/h2go/bin
#   --skip-gopls                  Skip installing gopls + gopls-mcp into /tmp/h2go/bin
#   --skip-h2go                   Skip building h2go + h2go-vm wrapper into /tmp/h2go/bin
#   -h, --help                    Show this help message

set -euo pipefail

# Ensure Go toolchain is on PATH in bare GemVM shells (needed for convergence-queue
# compile, golangci-lint Go-minor compatibility check, and gopls installation).
if ! command -v go >/dev/null 2>&1; then
  _latest_go_bin="$(ls -d /home/spark/go*/go/bin 2>/dev/null | sort -V | tail -n 1 || true)"
  if [[ -n "$_latest_go_bin" && -x "$_latest_go_bin/go" ]]; then
    export PATH="${_latest_go_bin}:${PATH}"
  elif [[ -x /home/spark/sdk/go/bin/go ]]; then
    export PATH="/home/spark/sdk/go/bin:${PATH}"
  fi
  unset _latest_go_bin
fi
if [[ -d /home/spark ]]; then
  mkdir -p /home/spark/gotmp
  export GOTMPDIR="${GOTMPDIR:-/home/spark/gotmp}"
  export TMPDIR="${TMPDIR:-/home/spark/gotmp}"
fi
export GOPRIVATE="${GOPRIVATE:-github.com/bdkaizer/*}"
export GONOSUMDB="${GONOSUMDB:-github.com/bdkaizer/*}"
export GOWORK="${GOWORK:-off}"

UA='Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)'
BOOT_SCRIPT_REV="v3.3-h2go-vm-pure"
H2GO_BIN_DIR="${H2GO_BIN_DIR:-${CINE_BIN_DIR:-/tmp/h2go/bin}}"
RUNTIME_DIR="${RUNTIME_DIR:-/tmp/spannercg-runtime}"
RUNTIME_TAR="${RUNTIME_TAR:-}"
GRAPH_DIR="${GRAPH_DIR:-/tmp/cine-graph-all}"
REPOS_DIR="${REPOS_DIR:-}"
BUNDLE_TAR="${BUNDLE_TAR:-}"
BUNDLE_TARS=()
SCIP_DIR="${SCIP_DIR:-}"
SCIP_TAR="${SCIP_TAR:-}"
SCIP_TARS=()
REPOS_FILTER="${REPOS_FILTER:-}"
NODE_VERSION="${NODE_VERSION:-}"
GOLANGCI_LINT_VERSION="${GOLANGCI_LINT_VERSION:-v2.15.0}"
GOPLS_VERSION="${GOPLS_VERSION:-v0.25.0}"
GOSMT_Z3_DIR="${GOSMT_Z3_DIR:-/tmp/z3-4.16.0}"
SKIP_GOLANGCI_LINT=0
SKIP_GOPLS=0
SKIP_H2GO=0
SKIP_Z3=0
PER_REPO=0
REFRESH=0
FORCE=0

BOOT_START_SEC="$(date +%s)"
BOOT_ORIG_ARGS="$*"
BOOT_STATE_ROOT=""
BOOT_LOG_FILE=""
BOOT_EVENTS_FILE=""
BOOT_FINISHED=0

boot_event() {
  local ev="$1"
  shift || true
  [[ -n "$BOOT_EVENTS_FILE" ]] || return 0
  mkdir -p "$(dirname "$BOOT_EVENTS_FILE")" 2>/dev/null || true
  local ts
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  if [[ $# -gt 0 ]]; then
    printf '%s host=gemvm event=%s %s\n' "$ts" "$ev" "$*" >> "$BOOT_EVENTS_FILE" 2>/dev/null || true
  else
    printf '%s host=gemvm event=%s\n' "$ts" "$ev" >> "$BOOT_EVENTS_FILE" 2>/dev/null || true
  fi
}

log() {
  printf '[h2go-gemvm] %s\n' "$*"
  if [[ -n "$BOOT_LOG_FILE" ]]; then
    printf '%s [INFO] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> "$BOOT_LOG_FILE" 2>/dev/null || true
  fi
}
warn() {
  printf '[h2go-gemvm] WARN: %s\n' "$*" >&2
  if [[ -n "$BOOT_LOG_FILE" ]]; then
    printf '%s [WARN] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> "$BOOT_LOG_FILE" 2>/dev/null || true
  fi
  boot_event "BOOT_WARN" "msg=$(printf '%q' "$*")"
}
die() {
  printf '[h2go-gemvm] ERROR: %s\n' "$*" >&2
  if [[ -n "$BOOT_LOG_FILE" ]]; then
    printf '%s [ERROR] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> "$BOOT_LOG_FILE" 2>/dev/null || true
  fi
  boot_event "BOOT_FAIL" "elapsed_s=$(( $(date +%s) - BOOT_START_SEC ))" "error=$(printf '%q' "$*")"
  BOOT_FINISHED=1
  exit 1
}

usage() {
  sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repos-dir)              REPOS_DIR="$2"; shift 2 ;;
    --bundle)                 BUNDLE_TARS+=("$2"); shift 2 ;;
    --scip-dir)               SCIP_DIR="$2"; shift 2 ;;
    --scip-tar)               SCIP_TARS+=("$2"); shift 2 ;;
    --repos)                  REPOS_FILTER="$2"; shift 2 ;;
    --bin-dir)                H2GO_BIN_DIR="$2"; shift 2 ;;
    --runtime-dir)            RUNTIME_DIR="$2"; shift 2 ;;
    --runtime-tar)            RUNTIME_TAR="$2"; shift 2 ;;
    --graph-dir)              GRAPH_DIR="$2"; shift 2 ;;
    --per-repo)               PER_REPO=1; shift ;;
    --refresh)                REFRESH=1; shift ;;
    --force)                  FORCE=1; shift ;;
    --node-version)           NODE_VERSION="$2"; shift 2 ;;
    --golangci-lint-version)  GOLANGCI_LINT_VERSION="$2"; shift 2 ;;
    --gopls-version)          GOPLS_VERSION="$2"; shift 2 ;;
    --skip-golangci-lint)     SKIP_GOLANGCI_LINT=1; shift ;;
    --skip-gopls)             SKIP_GOPLS=1; shift ;;
    --skip-h2go)              SKIP_H2GO=1; shift ;;
    --skip-z3)                SKIP_Z3=1; shift ;;
    -h|--help)                usage ;;
    *)                        die "Unknown option: $1 (use --help)" ;;
  esac
done

mkdir -p "$H2GO_BIN_DIR" "$RUNTIME_DIR/bin"
BOOT_STATE_ROOT="$(dirname "$H2GO_BIN_DIR")"
BOOT_LOG_FILE="${BOOT_STATE_ROOT}/boot.log"
BOOT_EVENTS_FILE="${BOOT_STATE_ROOT}/boot.events.log"
STAGE1_LOG_DIR=""
PID_NODE=""
PID_GL=""
PID_GOPLS=""
cleanup_on_exit() {
  local rc=$?
  for _p in "$PID_NODE" "$PID_GL" "$PID_GOPLS"; do
    if [[ -n "$_p" ]] && kill -0 "$_p" 2>/dev/null; then
      kill "$_p" 2>/dev/null || true
      wait "$_p" 2>/dev/null || true
    fi
  done
  if [[ -n "$STAGE1_LOG_DIR" && -d "$STAGE1_LOG_DIR" ]]; then
    rm -rf "$STAGE1_LOG_DIR"
  fi
  if [[ "$BOOT_FINISHED" -eq 0 && "$rc" -ne 0 ]]; then
    boot_event "BOOT_FAIL" "exit=${rc}" "elapsed_s=$(( $(date +%s) - BOOT_START_SEC ))"
  fi
}
trap cleanup_on_exit EXIT
boot_event "BOOT_START" "args=$(printf '%q' "$BOOT_ORIG_ARGS")"
# Maintain /tmp/cine-bin -> /tmp/h2go/bin symlink for legacy scripts/prompts when using default /tmp/h2go/bin.
if [[ "$H2GO_BIN_DIR" == "/tmp/h2go/bin" && ! -e "/tmp/cine-bin" ]]; then
  ln -s "/tmp/h2go/bin" "/tmp/cine-bin" 2>/dev/null || true
fi

# ---------------------------------------------------------------------------
# Fast warm-boot check (<1s when bundle/SCIP archives and toolchain are unchanged)
# ---------------------------------------------------------------------------
BOOT_STAMP_FILE="$(dirname "$H2GO_BIN_DIR")/.boot-stamp"
file_sha256() {
  local p="$1"
  if [[ -n "$p" && -f "$p" ]]; then
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum "$p" | awk '{print $1}'
    else
      stat -c '%s:%Y' "$p" 2>/dev/null || echo "present"
    fi
  else
    echo "none"
  fi
}

if [[ ${#BUNDLE_TARS[@]} -eq 0 && -n "$BUNDLE_TAR" ]]; then
  BUNDLE_TARS=("$BUNDLE_TAR")
fi
if [[ ${#SCIP_TARS[@]} -eq 0 && -n "$SCIP_TAR" ]]; then
  SCIP_TARS=("$SCIP_TAR")
fi

BUNDLE_STAMP=""
for _bt in "${BUNDLE_TARS[@]}"; do
  BUNDLE_STAMP+="${_bt}:$(file_sha256 "$_bt");"
done
SCIP_STAMP=""
for _st in "${SCIP_TARS[@]}"; do
  SCIP_STAMP+="${_st}:$(file_sha256 "$_st");"
done
unset _bt _st

CURRENT_BOOT_STAMP="${BOOT_SCRIPT_REV}|bundle=${BUNDLE_STAMP:-none}|scip=${SCIP_STAMP:-none}|scip_dir=${SCIP_DIR}|repos_dir=${REPOS_DIR}|graph=${GRAPH_DIR}|bin=${H2GO_BIN_DIR}|rt=${RUNTIME_DIR}|filter=${REPOS_FILTER}|per_repo=${PER_REPO}|gl=${GOLANGCI_LINT_VERSION}|gopls=${GOPLS_VERSION}|skip_gl=${SKIP_GOLANGCI_LINT}|skip_gopls=${SKIP_GOPLS}|skip_h2go=${SKIP_H2GO}|skip_z3=${SKIP_Z3}|z3_dir=${GOSMT_Z3_DIR}"
if [[ "$REFRESH" -eq 0 && "$FORCE" -eq 0 && -f "$BOOT_STAMP_FILE" ]]; then
  if [[ "$(cat "$BOOT_STAMP_FILE" 2>/dev/null || true)" == "$CURRENT_BOOT_STAMP" ]]; then
    _warm_ok=1
    [[ -x "${H2GO_BIN_DIR}/cg-explore" ]] || _warm_ok=0
    if [[ "$PER_REPO" -eq 0 && ! -d "${GRAPH_DIR}/.spannercg" ]]; then _warm_ok=0; fi
    if [[ "$SKIP_GOLANGCI_LINT" -eq 0 && ! -x "${H2GO_BIN_DIR}/golangci-lint" ]]; then _warm_ok=0; fi
    if [[ "$SKIP_GOPLS" -eq 0 && ( ! -x "${H2GO_BIN_DIR}/gopls" || ! -x "${H2GO_BIN_DIR}/gopls-mcp" ) ]]; then _warm_ok=0; fi
    if [[ "$SKIP_H2GO" -eq 0 && ( ! -x "${H2GO_BIN_DIR}/h2go" || ! -x "${H2GO_BIN_DIR}/h2go-vm" ) ]]; then _warm_ok=0; fi
    if [[ "$SKIP_Z3" -eq 0 && -f "/tmp/cine-gemvm-repos/gosmt-cmplt/scripts/setup-z3.sh" && ! -x "${H2GO_BIN_DIR}/z3" ]]; then _warm_ok=0; fi
    if [[ "$_warm_ok" -eq 1 ]]; then
      log "GemVM toolchain warm-cached (<1s): ${H2GO_BIN_DIR}"
      boot_event "BOOT_WARM_HIT" "elapsed_s=$(( $(date +%s) - BOOT_START_SEC ))"
      BOOT_FINISHED=1
      exit 0
    fi
  fi
fi

# ---------------------------------------------------------------------------
# Stage 1 (Parallel Cold Boot): Node/SpannerCG, golangci-lint, and gopls binary
# ---------------------------------------------------------------------------
install_node_spannercg() {
  if [[ -n "$RUNTIME_TAR" && -f "$RUNTIME_TAR" && ! -x "$RUNTIME_DIR/spannercg/node_modules/.bin/spannercg" ]]; then
    log "Extracting pre-built runtime from ${RUNTIME_TAR}..."
    tar -xf "$RUNTIME_TAR" -C "$RUNTIME_DIR"
  fi

  if [[ ! -x "$RUNTIME_DIR/node/bin/node" ]]; then
    mkdir -p "$RUNTIME_DIR/node"
    local nv="$NODE_VERSION"
    if [[ -z "$nv" ]]; then
      nv="$(curl -fsSL -A "$UA" https://nodejs.org/dist/index.json | python3 -c '
import json, sys
for entry in json.load(sys.stdin):
    if entry["version"].startswith("v22."):
        print(entry["version"])
        break
')"
    fi
    [[ -n "$nv" ]] || die "Failed to resolve Node v22.x version"
    log "Installing Node ${nv} (linux-x64) into ${RUNTIME_DIR}/node..."
    curl -fsSL -A "$UA" "https://nodejs.org/dist/${nv}/node-${nv}-linux-x64.tar.xz" \
      | tar -xJf - --strip-components=1 -C "$RUNTIME_DIR/node"
  fi

  export PATH="${H2GO_BIN_DIR}:${RUNTIME_DIR}/node/bin:${RUNTIME_DIR}/spannercg/node_modules/.bin:${RUNTIME_DIR}/bin:${PATH}"

  if [[ ! -x "$RUNTIME_DIR/spannercg/node_modules/.bin/spannercg" ]]; then
    mkdir -p "$RUNTIME_DIR/spannercg"
    log "Installing @google-cloud/spannercg into ${RUNTIME_DIR}/spannercg..."
    npm install --prefix "$RUNTIME_DIR/spannercg" --no-audit --no-fund --loglevel=error @google-cloud/spannercg
  fi

  ln -sf "$RUNTIME_DIR/node/bin/node" "${H2GO_BIN_DIR}/node"
  ln -sf "$RUNTIME_DIR/spannercg/node_modules/.bin/spannercg" "${H2GO_BIN_DIR}/spannercg"
  log "Runtime ready: node $(node -v), spannercg $(spannercg --version)"
}

golangci_lint_compatible() {
  local bin="$1"
  [[ -x "$bin" ]] || return 1
  local out
  out="$("$bin" --version 2>/dev/null || true)"
  [[ -n "$out" ]] || return 1
  if command -v go >/dev/null 2>&1; then
    local host_minor lint_minor
    host_minor="$(go env GOVERSION 2>/dev/null | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
    lint_minor="$(printf '%s\n' "$out" | sed -nE 's/.*built with go1\.([0-9]+).*/\1/p')"
    if [[ -n "$host_minor" && -n "$lint_minor" && "$lint_minor" -lt "$host_minor" ]]; then
      return 1
    fi
  fi
  return 0
}

install_golangci_lint_bin() {
  local gl_target="${H2GO_BIN_DIR}/golangci-lint"
  local gl_ver="${GOLANGCI_LINT_VERSION}"
  local gl_ver_no_v="${gl_ver#v}"
  local gl_sha256_v2150_amd64="9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea"

  if golangci_lint_compatible "$gl_target"; then
    log "golangci-lint already ready: $("$gl_target" --version 2>/dev/null)"
  elif command -v golangci-lint >/dev/null 2>&1 && golangci_lint_compatible "$(command -v golangci-lint)"; then
    ln -sf "$(command -v golangci-lint)" "$gl_target"
    log "Linked existing golangci-lint into ${gl_target}: $("$gl_target" --version 2>/dev/null)"
  else
    local gl_arch=""
    case "$(uname -m)" in
      x86_64|amd64)  gl_arch="amd64" ;;
      aarch64|arm64) gl_arch="arm64" ;;
    esac
    local gl_installed=0

    if [[ -n "$gl_arch" ]] && command -v curl >/dev/null 2>&1; then
      local gl_tmp gl_tar gl_url gl_hash_ok got_hash gl_cand
      gl_tmp="$(mktemp -d /tmp/golangci-lint-dl.XXXXXX)"
      gl_tar="${gl_tmp}/golangci-lint.tar.gz"
      gl_url="https://github.com/golangci/golangci-lint/releases/download/${gl_ver}/golangci-lint-${gl_ver_no_v}-linux-${gl_arch}.tar.gz"
      log "Installing golangci-lint ${gl_ver} (linux-${gl_arch}) from release tarball..."
      if curl -fsSL --max-time 45 -A "$UA" -o "$gl_tar" "$gl_url" 2>/dev/null; then
        gl_hash_ok=1
        if [[ "$gl_ver" == "v2.15.0" && "$gl_arch" == "amd64" ]] && command -v sha256sum >/dev/null 2>&1; then
          got_hash="$(sha256sum "$gl_tar" | awk '{print tolower($1)}')"
          if [[ "$got_hash" != "$gl_sha256_v2150_amd64" ]]; then
            warn "golangci-lint tarball SHA-256 mismatch (got ${got_hash}); falling back to go install"
            gl_hash_ok=0
          fi
        fi
        if [[ "$gl_hash_ok" -eq 1 ]] && tar -xzf "$gl_tar" -C "$gl_tmp" 2>/dev/null; then
          gl_cand="${gl_tmp}/golangci-lint-${gl_ver_no_v}-linux-${gl_arch}/golangci-lint"
          if [[ -f "$gl_cand" ]]; then
            chmod 0755 "$gl_cand"
            if golangci_lint_compatible "$gl_cand"; then
              mv -f "$gl_cand" "$gl_target"
              gl_installed=1
              log "Installed golangci-lint via tarball: $("$gl_target" --version 2>/dev/null)"
            else
              warn "Prebuilt golangci-lint ${gl_ver} was built with an older Go toolchain; falling back to go install"
            fi
          fi
        fi
      else
        warn "Failed to download golangci-lint ${gl_ver} tarball; falling back to go install"
      fi
      rm -rf "$gl_tmp"
    fi

    if [[ "$gl_installed" -eq 0 ]] && command -v go >/dev/null 2>&1 && [[ "${GOPROXY:-}" != "off" ]]; then
      log "Installing golangci-lint ${gl_ver} via go install into ${H2GO_BIN_DIR}..."
      if GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${gl_ver}"; then
        if golangci_lint_compatible "$gl_target"; then
          gl_installed=1
          log "Installed golangci-lint via go install: $("$gl_target" --version 2>/dev/null)"
        fi
      else
        warn "go install golangci-lint@${gl_ver} failed"
      fi
    fi

    if [[ "$gl_installed" -eq 0 ]]; then
      warn "golangci-lint could not be installed into ${gl_target}"
    fi
  fi

  if [[ -x "$gl_target" && -d "${RUNTIME_DIR}/bin" ]]; then
    ln -sf "$gl_target" "${RUNTIME_DIR}/bin/golangci-lint"
  fi
}

install_gopls_bin() {
  local gopls_target="${H2GO_BIN_DIR}/gopls"
  if [[ -x "$gopls_target" ]] && "$gopls_target" version >/dev/null 2>&1; then
    log "gopls already ready: $("$gopls_target" version 2>/dev/null | head -n 1)"
    return 0
  fi
  local existing_gopls=""
  if command -v gopls >/dev/null 2>&1 && [[ "$(command -v gopls)" != "$gopls_target" ]]; then
    existing_gopls="$(command -v gopls)"
  else
    local _cand
    for _cand in \
      "$HOME/go/bin/gopls" \
      "$HOME/.local/bin/gopls" \
      /home/spark/go*/go/bin/gopls \
      /home/spark/go*/bin/gopls \
      /home/spark/sdk/go/bin/gopls; do
      if [[ -x "$_cand" ]]; then
        existing_gopls="$_cand"
        break
      fi
    done
  fi

  if [[ -n "$existing_gopls" ]] && "$existing_gopls" mcp -help >/dev/null 2>&1; then
    ln -sf "$existing_gopls" "$gopls_target"
    log "Linked existing gopls into ${gopls_target}: $("$gopls_target" version 2>/dev/null | head -n 1)"
  elif command -v go >/dev/null 2>&1 && [[ "${GOPROXY:-}" != "off" ]]; then
    log "Installing golang.org/x/tools/gopls@${GOPLS_VERSION} into ${H2GO_BIN_DIR}..."
    if GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "golang.org/x/tools/gopls@${GOPLS_VERSION}" \
       || GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "golang.org/x/tools/gopls@latest"; then
      log "Installed gopls: $("$gopls_target" version 2>/dev/null | head -n 1)"
    else
      warn "go install gopls failed"
    fi
  else
    warn "gopls not found and GOPROXY=off; skipping gopls binary install"
  fi
}

STAGE1_LOG_DIR="$(mktemp -d /tmp/h2go-stage1.XXXXXX)"
STAGE1_START_SEC="$(date +%s)"

install_node_spannercg >"${STAGE1_LOG_DIR}/node.log" 2>&1 &
PID_NODE=$!

if [[ "$SKIP_GOLANGCI_LINT" -eq 0 ]]; then
  install_golangci_lint_bin >"${STAGE1_LOG_DIR}/gl.log" 2>&1 &
  PID_GL=$!
fi

if [[ "$SKIP_GOPLS" -eq 0 ]]; then
  install_gopls_bin >"${STAGE1_LOG_DIR}/gopls.log" 2>&1 &
  PID_GOPLS=$!
fi

NODE_RC=0
wait "$PID_NODE" || NODE_RC=$?
cat "${STAGE1_LOG_DIR}/node.log" | tee -a "$BOOT_LOG_FILE"
if [[ "$NODE_RC" -ne 0 ]]; then
  die "Node/spannercg bootstrap failed (exit ${NODE_RC})"
fi

GL_RC=0
if [[ -n "$PID_GL" ]]; then
  wait "$PID_GL" || GL_RC=$?
  cat "${STAGE1_LOG_DIR}/gl.log" | tee -a "$BOOT_LOG_FILE"
  if [[ "$GL_RC" -ne 0 ]]; then
    warn "golangci-lint background install exited ${GL_RC} (continuing)"
  fi
fi

GOPLS_RC=0
if [[ -n "$PID_GOPLS" ]]; then
  wait "$PID_GOPLS" || GOPLS_RC=$?
  cat "${STAGE1_LOG_DIR}/gopls.log" | tee -a "$BOOT_LOG_FILE"
  if [[ "$GOPLS_RC" -ne 0 ]]; then
    warn "gopls background install exited ${GOPLS_RC} (continuing)"
  fi
fi
boot_event "BOOT_STAGE1" "node_rc=${NODE_RC}" "gl_rc=${GL_RC}" "gopls_rc=${GOPLS_RC}" "elapsed_s=$(( $(date +%s) - STAGE1_START_SEC ))"

export PATH="${H2GO_BIN_DIR}:${RUNTIME_DIR}/node/bin:${RUNTIME_DIR}/spannercg/node_modules/.bin:${RUNTIME_DIR}/bin:${PATH}"

# ---------------------------------------------------------------------------
# Step 2: Install cg-explore one-shot SpannerCG MCP query helper into /tmp/h2go/bin
# ---------------------------------------------------------------------------
cat << 'EXPLORE_EOF' > "$H2GO_BIN_DIR/cg-explore"
#!/usr/bin/env bash
set -euo pipefail

RUNTIME_DIR="${SPANNERCG_RUNTIME_DIR:-/tmp/spannercg-runtime}"
if [[ -d "${RUNTIME_DIR}/node/bin" ]]; then
  export PATH="${RUNTIME_DIR}/node/bin:${RUNTIME_DIR}/spannercg/node_modules/.bin:${PATH}"
fi

if [[ $# -lt 2 ]]; then
  echo "Usage: cg-explore <repo-or-workspace-dir> <query> [--raw]" >&2
  exit 2
fi

TARGET_DIR="$1"
QUERY="$2"
RAW_MODE="${3:-}"

node - "$TARGET_DIR" "$QUERY" "$RAW_MODE" << 'NODE_EOF'
const { spawn } = require('child_process');
const path = require('path');

const targetDir = path.resolve(process.argv[2]);
const query = process.argv[3];
const rawMode = process.argv[4] === '--raw';

const child = spawn('spannercg', ['serve', '--mcp'], {
  cwd: targetDir,
  stdio: ['pipe', 'pipe', 'pipe'],
});

let buf = '';
let stderrBuf = '';
let stage = 'init';
let done = false;

const timer = setTimeout(() => {
  if (!done) {
    console.error('cg-explore timed out after 30s');
    if (stderrBuf) console.error(stderrBuf);
    child.kill('SIGKILL');
    process.exit(124);
  }
}, 30000);

function send(msg) {
  child.stdin.write(JSON.stringify(msg) + '\n');
}

child.stderr.on('data', (d) => { stderrBuf += d.toString(); });

child.stdout.on('data', (chunk) => {
  buf += chunk.toString();
  let nl;
  while ((nl = buf.indexOf('\n')) !== -1) {
    const line = buf.slice(0, nl).trim();
    buf = buf.slice(nl + 1);
    if (!line) continue;
    let msg;
    try { msg = JSON.parse(line); } catch { continue; }
    if (msg.id === 1 && stage === 'init') {
      stage = 'tools';
      send({ jsonrpc: '2.0', method: 'notifications/initialized' });
      send({ jsonrpc: '2.0', id: 2, method: 'tools/list', params: {} });
    } else if (msg.id === 2 && stage === 'tools') {
      const tools = (msg.result && msg.result.tools) || [];
      const exploreTool = tools.find((t) => t.name === 'spannercg_explore') || tools[0];
      if (!exploreTool) {
        console.error('No MCP tools exposed by spannercg serve --mcp');
        done = true; clearTimeout(timer); child.kill(); process.exit(1);
      }
      stage = 'call';
      send({
        jsonrpc: '2.0',
        id: 3,
        method: 'tools/call',
        params: {
          name: exploreTool.name,
          arguments: { query },
        },
      });
    } else if (msg.id === 3 && stage === 'call') {
      done = true;
      clearTimeout(timer);
      if (rawMode) {
        console.log(JSON.stringify(msg.result || msg.error, null, 2));
      } else if (msg.error) {
        console.error('MCP error:', JSON.stringify(msg.error));
        child.kill();
        process.exit(1);
      } else {
        const content = (msg.result && msg.result.content) || [];
        for (const item of content) {
          if (item.type === 'text') console.log(item.text);
          else console.log(JSON.stringify(item, null, 2));
        }
      }
      child.kill();
      process.exit(0);
    }
  }
});

child.on('exit', (code) => {
  if (!done) {
    clearTimeout(timer);
    console.error(`spannercg serve --mcp exited unexpectedly (${code})`);
    if (stderrBuf) console.error(stderrBuf);
    process.exit(code || 1);
  }
});

send({
  jsonrpc: '2.0',
  id: 1,
  method: 'initialize',
  params: {
    protocolVersion: '2024-11-05',
    capabilities: {},
    clientInfo: { name: 'cg-explore', version: '1.0.0' },
  },
});
NODE_EOF
EXPLORE_EOF
chmod 0755 "$H2GO_BIN_DIR/cg-explore"
ln -sf "$H2GO_BIN_DIR/cg-explore" "$RUNTIME_DIR/bin/cg-explore"

# ---------------------------------------------------------------------------
# Step 3: Resolve source repos and optional SCIP archive(s)
# ---------------------------------------------------------------------------
if [[ ${#SCIP_TARS[@]} -gt 0 ]]; then
  SCIP_DIR="${SCIP_DIR:-/tmp/cine-scip}"
  mkdir -p "$SCIP_DIR"
  for _st in "${SCIP_TARS[@]}"; do
    [[ -n "$_st" && -f "$_st" ]] || continue
    log "Extracting SCIP archive ${_st} into ${SCIP_DIR}..."
    tar -xf "$_st" -C "$SCIP_DIR"
  done
  unset _st
fi

STAGING_REPOS="/tmp/cine-gemvm-repos"
if [[ ${#BUNDLE_TARS[@]} -gt 0 ]]; then
  BUNDLE_STAGE="/tmp/cine-bundles"
  mkdir -p "$BUNDLE_STAGE" "$STAGING_REPOS"
  rm -f "$BUNDLE_STAGE"/manifest.*.json
  for _bt in "${BUNDLE_TARS[@]}"; do
    [[ -n "$_bt" && -f "$_bt" ]] || continue
    log "Extracting ${_bt} into ${BUNDLE_STAGE}..."
    tar -xf "$_bt" -C "$BUNDLE_STAGE"
    if [[ -f "${BUNDLE_STAGE}/manifest.json" ]]; then
      _mstem="$(basename "$_bt" .tar.gz)"
      _mstem="${_mstem%.tar.xz}"
      cp -f "${BUNDLE_STAGE}/manifest.json" "${BUNDLE_STAGE}/manifest.${_mstem}.json"
    fi
  done
  unset _bt _mstem
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$BUNDLE_STAGE" << 'PY_MANIFEST_EOF' || true
import glob, json, os, sys
stage = sys.argv[1]
paths = sorted(glob.glob(os.path.join(stage, "manifest.*.json")))
if len(paths) < 2:
    sys.exit(0)
merged = {"version": 1, "generated_utc": "", "repos": []}
by_name = {}
for p in paths:
    try:
        with open(p, "r", encoding="utf-8") as f:
            m = json.load(f)
    except Exception:
        continue
    ts = str(m.get("generated_utc") or "")
    if ts > merged["generated_utc"]:
        merged["generated_utc"] = ts
        if m.get("host"):
            merged["host"] = m["host"]
        if m.get("repos_root"):
            merged["repos_root"] = m["repos_root"]
    for r in m.get("repos") or []:
        name = str(r.get("name") or "").strip()
        if name:
            by_name[name] = r
merged["repos"] = [by_name[k] for k in sorted(by_name)]
tmp = os.path.join(stage, ".manifest.merged.json")
with open(tmp, "w", encoding="utf-8") as f:
    json.dump(merged, f, indent=2)
    f.write("\n")
os.replace(tmp, os.path.join(stage, "manifest.json"))
PY_MANIFEST_EOF
  fi
  if [[ -z "$SCIP_DIR" ]]; then
    SCIP_DIR="$BUNDLE_STAGE"
  fi
  for b in "$BUNDLE_STAGE"/*.bundle; do
    [[ -f "$b" ]] || continue
    rname="$(basename "$b" .bundle)"
    if [[ -n "$REPOS_DIR" && -d "$REPOS_DIR/$rname/.git" ]]; then
      continue
    fi
    rm -rf "${STAGING_REPOS:?}/${rname}"
    git clone -q "$b" "${STAGING_REPOS}/${rname}"
  done
  if [[ -z "$REPOS_DIR" ]]; then
    REPOS_DIR="$STAGING_REPOS"
  fi
fi

[[ -n "$REPOS_DIR" && -d "$REPOS_DIR" ]] || die "Provide --repos-dir <dir> (with hydrated repos) or --bundle <cine-workspace.tar.gz>"

repo_allowed() {
  local name="$1"
  [[ -z "$REPOS_FILTER" ]] && return 0
  IFS=',' read -ra wanted <<< "$REPOS_FILTER"
  for w in "${wanted[@]}"; do
    [[ "$w" == "$name" ]] && return 0
  done
  return 1
}

# Collect repo directories (prefer live checkouts in REPOS_DIR, supplement from STAGING_REPOS if bundle was also given)
declare -A REPO_PATHS=()
if [[ -d "$STAGING_REPOS" ]]; then
  for d in "$STAGING_REPOS"/*; do
    [[ -d "$d/.git" ]] || continue
    rname="$(basename "$d")"
    repo_allowed "$rname" && REPO_PATHS["$rname"]="$d"
  done
fi
for d in "$REPOS_DIR"/*; do
  [[ -d "$d/.git" ]] || continue
  rname="$(basename "$d")"
  repo_allowed "$rname" && REPO_PATHS["$rname"]="$d"
done

[[ ${#REPO_PATHS[@]} -gt 0 ]] || die "No git repositories found in ${REPOS_DIR}"

# ---------------------------------------------------------------------------
# Step 4: Index (Unified cross-repo shadow workspace OR per-repo in-place)
# ---------------------------------------------------------------------------
ensure_git_exclude() {
  local repo_dir="$1"
  local excl="$repo_dir/.git/info/exclude"
  mkdir -p "$(dirname "$excl")"
  touch "$excl"
  grep -qxF '.spannercg/' "$excl" || printf '\n.spannercg/\n' >> "$excl"
  if ! git -C "$repo_dir" ls-files --error-unmatch spannercg.json >/dev/null 2>&1; then
    grep -qxF 'spannercg.json' "$excl" || printf 'spannercg.json\n' >> "$excl"
  fi
}

if [[ "$PER_REPO" -eq 1 ]]; then
  for rname in $(printf '%s\n' "${!REPO_PATHS[@]}" | sort); do
    rdir="${REPO_PATHS[$rname]}"
    ensure_git_exclude "$rdir"
    SCIP_ARGS=()
    if [[ -n "$SCIP_DIR" && -f "$SCIP_DIR/${rname}.scip" ]]; then
      SCIP_ARGS+=(--scip "$SCIP_DIR/${rname}.scip")
    fi
    log "Indexing ${rname} in-place (${rdir})..."
    ( cd "$rdir" && spannercg index "${SCIP_ARGS[@]}" )
  done
  log "Done (per-repo mode). Query with: ${H2GO_BIN_DIR}/cg-explore <repo-dir> \"<query>\""
else
  # Unified cross-repo shadow workspace mode (default)
  if [[ "$REFRESH" -eq 0 || ! -d "$GRAPH_DIR/.spannercg" ]]; then
    rm -rf "$GRAPH_DIR"
    mkdir -p "$GRAPH_DIR"
  fi

  SCIP_ARGS=()
  REPO_LIST=()
  for rname in $(printf '%s\n' "${!REPO_PATHS[@]}" | sort); do
    rdir="${REPO_PATHS[$rname]}"
    REPO_LIST+=("$rname")
    rm -rf "${GRAPH_DIR:?}/${rname}"
    cp -a "$rdir" "${GRAPH_DIR}/${rname}"
    rm -rf "${GRAPH_DIR}/${rname}/.git" "${GRAPH_DIR}/${rname}/.spannercg" \
      "${GRAPH_DIR}/${rname}/runs" "${GRAPH_DIR}/${rname}/workloads" \
      "${GRAPH_DIR}/${rname}/spec/lean/.lake" "${GRAPH_DIR}/${rname}/h2go" "${GRAPH_DIR}/${rname}/charness2go"
    find "${GRAPH_DIR}/${rname}" -maxdepth 2 -name '*.test' -type f -delete 2>/dev/null || true
    if [[ -n "$SCIP_DIR" && -f "$SCIP_DIR/${rname}.scip" ]]; then
      SCIP_ARGS+=(--scip "$SCIP_DIR/${rname}.scip")
    fi
  done

  log "Prepared unified shadow workspace (${GRAPH_DIR}) with ${#REPO_LIST[@]} repos: ${REPO_LIST[*]}"

  pushd "$GRAPH_DIR" >/dev/null
  if [[ ! -d ".git" ]]; then
    git init -q -b main
    git config user.name "gemvm"
    git config user.email "gemvm@local"
  fi
  git add -A
  git commit -q --allow-empty -m "workspace snapshot"

  if [[ "$REFRESH" -eq 1 && -d ".spannercg" ]]; then
    log "Refreshing unified cross-repo index..."
    spannercg sync "${SCIP_ARGS[@]}" || spannercg index "${SCIP_ARGS[@]}"
  else
    log "Building unified cross-repo index..."
    spannercg index "${SCIP_ARGS[@]}"
  fi
  popd >/dev/null

  log "SpannerCG graph ready. Query across all ${#REPO_LIST[@]} repos with:"
  log "  ${H2GO_BIN_DIR}/cg-explore ${GRAPH_DIR} \"<your question>\""
fi

# ---------------------------------------------------------------------------
# Step 5: Build shared `convergence-queue` CLI into /tmp/h2go/bin (pure Go stdlib)
# ---------------------------------------------------------------------------
if [[ ( ! -x "${H2GO_BIN_DIR}/convergence-queue" || "$FORCE" -eq 1 || "$REFRESH" -eq 0 ) ]] && command -v go >/dev/null 2>&1; then
  CQ_SRC=""
  CQ_TMP=""
  if [[ -n "${REPO_PATHS[cine-tools]:-}" && -d "${REPO_PATHS[cine-tools]}/cmd/convergence-queue" ]]; then
    CQ_SRC="${REPO_PATHS[cine-tools]}"
  elif [[ -f "/tmp/cine-bundles/cine-tools.bundle" ]]; then
    CQ_TMP="$(mktemp -d /tmp/cine-tools-cq.XXXXXX)"
    if git clone -q /tmp/cine-bundles/cine-tools.bundle "$CQ_TMP" >/dev/null 2>&1; then
      CQ_SRC="$CQ_TMP"
    fi
  fi
  if [[ -n "$CQ_SRC" && -d "${CQ_SRC}/cmd/convergence-queue" ]]; then
    if ( cd "$CQ_SRC" && GOWORK=off go build -o "${H2GO_BIN_DIR}/convergence-queue" ./cmd/convergence-queue ); then
      log "Built shared convergence-queue CLI: ${H2GO_BIN_DIR}/convergence-queue"
    else
      warn "Failed to build convergence-queue from ${CQ_SRC}"
    fi
  fi
  [[ -n "$CQ_TMP" ]] && rm -rf "$CQ_TMP"
fi

# ---------------------------------------------------------------------------
# Step 6: Install `gopls-mcp` CLI wrapper into /tmp/h2go/bin
# (golangci-lint & gopls binaries were installed in parallel during Stage 1)
# ---------------------------------------------------------------------------
if [[ "$SKIP_GOPLS" -eq 0 ]]; then
  cat << 'GOPLS_MCP_EOF' > "${H2GO_BIN_DIR}/gopls-mcp"
#!/usr/bin/env bash
# gopls-mcp — One-shot CLI wrapper around `gopls mcp` (Google's official Go MCP server).
# Installed in /tmp/h2go/bin/gopls-mcp by spannercg-omni-boot-gemvm.sh.
#
# Usage:
#   gopls-mcp diag <repo-dir> [file...]            # Workspace build/type diagnostics (+ optional active file lints)
#   gopls-mcp api <repo-dir> <pkg-path>...         # Public Go package API summary (incl. GOMODCACHE dependencies)
#   gopls-mcp refs <repo-dir> <file> <symbol>      # Compiler-exact references to symbol (`Foo`, `T.M`, `pkg.T.M`)
#   gopls-mcp context <repo-dir> <file>            # Cross-file intra/inter-package dependency summary for <file>
#   gopls-mcp search <repo-dir> <query>            # Fuzzy Go symbol search across workspace (<= 100 symbols)
#   gopls-mcp rename <repo-dir> <file> <sym> <new> # Type-safe workspace rename diff preview
#   gopls-mcp workspace <repo-dir>                 # Summarize Go modules & workspace layout
#   gopls-mcp vulncheck <repo-dir> [pattern]       # Reachability vulnerability check (default ./...)
#   gopls-mcp tools <repo-dir>                     # List available gopls MCP tool schemas
#   gopls-mcp call <repo-dir> <tool> '<json-args>' # Raw MCP tool call
set -euo pipefail

SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PATH="${SELF_DIR}:/tmp/h2go/bin:${HOME:-/root}/go/bin:/usr/local/go/bin:${PATH}"

if [[ $# -eq 0 || "$1" == "-h" || "$1" == "--help" || "$1" == "help" ]]; then
  sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'
  exit 0
fi

if ! command -v gopls >/dev/null 2>&1; then
  echo "gopls-mcp: gopls binary not found on PATH (${PATH})" >&2
  exit 1
fi

python3 - "$@" << 'PY_EOF'
import json
import os
import subprocess
import sys
import tempfile
import threading

args = sys.argv[1:]
raw_mode = False
if args and args[0] == "--raw":
    raw_mode = True
    args = args[1:]

if len(args) < 2:
    sys.stderr.write("Usage: gopls-mcp [--raw] <diag|api|refs|context|search|rename|workspace|vulncheck|tools|call> <repo-dir> [args...] [--raw]\n")
    sys.exit(2)

sub = args[0]
repo_dir = os.path.abspath(args[1])
rest = args[2:]

# Allow trailing `--raw` when it is an extra optional flag rather than the sole required argument.
min_required = {
    "tools": 0, "diag": 0, "diagnostics": 0, "workspace": 0, "vulncheck": 0,
    "api": 1, "context": 1, "search": 1, "call": 1,
    "refs": 2, "rename": 3,
}.get(sub, 0)
if rest and rest[-1] == "--raw" and len(rest) > min_required:
    raw_mode = True
    rest = rest[:-1]

if not os.path.isdir(repo_dir):
    sys.stderr.write(f"gopls-mcp: directory does not exist: {repo_dir}\n")
    sys.exit(2)

def resolve_file(p: str) -> str:
    if os.path.isabs(p):
        return p
    cand_cwd = os.path.abspath(p)
    if os.path.exists(cand_cwd):
        return cand_cwd
    return os.path.abspath(os.path.join(repo_dir, p))

tool_name = ""
tool_args = {}

if sub == "tools":
    tool_name = "__list__"
elif sub in ("diag", "diagnostics"):
    tool_name = "go_diagnostics"
    if rest:
        tool_args = {"files": [resolve_file(f) for f in rest]}
elif sub == "api":
    if not rest:
        sys.stderr.write("Usage: gopls-mcp api <repo-dir> <package-import-path>...\n")
        sys.exit(2)
    tool_name = "go_package_api"
    tool_args = {"packagePaths": rest}
elif sub == "refs":
    if len(rest) < 2:
        sys.stderr.write("Usage: gopls-mcp refs <repo-dir> <file> <symbol>\n")
        sys.exit(2)
    tool_name = "go_symbol_references"
    tool_args = {"file": resolve_file(rest[0]), "symbol": rest[1]}
elif sub == "context":
    if len(rest) < 1:
        sys.stderr.write("Usage: gopls-mcp context <repo-dir> <file>\n")
        sys.exit(2)
    tool_name = "go_file_context"
    tool_args = {"file": resolve_file(rest[0])}
elif sub == "search":
    if len(rest) < 1:
        sys.stderr.write("Usage: gopls-mcp search <repo-dir> <query>\n")
        sys.exit(2)
    tool_name = "go_search"
    tool_args = {"query": rest[0]}
elif sub == "rename":
    if len(rest) < 3:
        sys.stderr.write("Usage: gopls-mcp rename <repo-dir> <file> <symbol> <new-name>\n")
        sys.exit(2)
    tool_name = "go_rename_symbol"
    tool_args = {"file": resolve_file(rest[0]), "symbol": rest[1], "new_name": rest[2]}
elif sub == "workspace":
    tool_name = "go_workspace"
    tool_args = {"dir": repo_dir}
elif sub == "vulncheck":
    tool_name = "go_vulncheck"
    tool_args = {"dir": repo_dir, "pattern": rest[0] if rest else "./..."}
elif sub == "call":
    if len(rest) < 1:
        sys.stderr.write("Usage: gopls-mcp call <repo-dir> <tool-name> ['{\"json\":\"args\"}']\n")
        sys.exit(2)
    tool_name = rest[0]
    if len(rest) >= 2 and rest[1].strip():
        try:
            parsed_args = json.loads(rest[1])
        except json.JSONDecodeError as exc:
            sys.stderr.write(f"gopls-mcp: invalid JSON arguments: {exc}\n")
            sys.exit(2)
        if not isinstance(parsed_args, dict):
            sys.stderr.write("gopls-mcp: tool arguments must decode to a JSON object\n")
            sys.exit(2)
        tool_args = parsed_args
else:
    sys.stderr.write(f"gopls-mcp: unknown subcommand {sub!r}\n")
    sys.exit(2)

env = os.environ.copy()
env.setdefault("GOWORK", "off")

stderr_tmp = tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace")
proc = subprocess.Popen(
    ["gopls", "mcp"],
    cwd=repo_dir,
    env=env,
    stdin=subprocess.PIPE,
    stdout=subprocess.PIPE,
    stderr=stderr_tmp,
    text=True,
)

timed_out = False
def watchdog():
    global timed_out
    timed_out = True
    try:
        proc.kill()
    except Exception:
        pass

timer = threading.Timer(60.0, watchdog)
timer.daemon = True
timer.start()

def read_stderr_tail() -> str:
    try:
        stderr_tmp.flush()
        stderr_tmp.seek(0)
        data = stderr_tmp.read()
        return data[-4096:] if len(data) > 4096 else data
    except Exception:
        return ""

def send(msg):
    try:
        proc.stdin.write(json.dumps(msg) + "\n")
        proc.stdin.flush()
    except (BrokenPipeError, OSError):
        pass

def recv_id(want_id):
    while True:
        line = proc.stdout.readline()
        if not line:
            err_tail = read_stderr_tail()
            if timed_out:
                sys.stderr.write("gopls-mcp: timed out after 60s\n")
                sys.exit(124)
            sys.stderr.write(f"gopls mcp exited before replying to id={want_id}: {err_tail}\n")
            sys.exit(1)
        line = line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except json.JSONDecodeError:
            continue
        if msg.get("id") == want_id:
            return msg

try:
    send({
        "jsonrpc": "2.0",
        "id": 1,
        "method": "initialize",
        "params": {
            "protocolVersion": "2024-11-05",
            "capabilities": {},
            "clientInfo": {"name": "gopls-mcp-cli", "version": "1.0.0"},
        },
    })
    recv_id(1)
    send({"jsonrpc": "2.0", "method": "notifications/initialized"})

    if tool_name == "__list__":
        send({"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}})
        resp = recv_id(2)
        if raw_mode:
            print(json.dumps(resp.get("result") if resp.get("result") is not None else resp, indent=2))
            if "error" in resp:
                sys.exit(1)
        elif "error" in resp:
            sys.stderr.write("gopls MCP error: " + json.dumps(resp["error"]) + "\n")
            sys.exit(1)
        else:
            for t in (resp.get("result") or {}).get("tools") or []:
                desc = (t.get("description") or "").strip().splitlines()[0] if t.get("description") else ""
                print(f"{t.get('name'):24s}  {desc}")
    else:
        send({
            "jsonrpc": "2.0",
            "id": 3,
            "method": "tools/call",
            "params": {"name": tool_name, "arguments": tool_args},
        })
        resp = recv_id(3)
        res_obj = resp.get("result") if isinstance(resp.get("result"), dict) else {}
        if raw_mode:
            payload = resp.get("result") if resp.get("result") is not None else resp.get("error")
            print(json.dumps(payload, indent=2))
            if "error" in resp or res_obj.get("isError"):
                sys.exit(1)
        elif "error" in resp:
            sys.stderr.write("gopls MCP error: " + json.dumps(resp["error"]) + "\n")
            sys.exit(1)
        else:
            for item in res_obj.get("content") or []:
                if item.get("type") == "text":
                    txt = item.get("text", "")
                    if txt:
                        print(txt, end="" if txt.endswith("\n") else "\n")
                else:
                    print(json.dumps(item, indent=2))
            if res_obj.get("isError"):
                sys.exit(1)
finally:
    timer.cancel()
    try:
        if proc.stdin:
            proc.stdin.close()
    except Exception:
        pass
    try:
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=2.0)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=1.0)
    except Exception:
        pass
    try:
        stderr_tmp.close()
    except Exception:
        pass
PY_EOF
GOPLS_MCP_EOF
  chmod 0755 "${H2GO_BIN_DIR}/gopls-mcp"
  log "Installed gopls-mcp CLI wrapper: ${H2GO_BIN_DIR}/gopls-mcp"
fi

# ---------------------------------------------------------------------------
# Step 8: Build `h2go` + `h2go-vm` into /tmp/h2go/bin
# ---------------------------------------------------------------------------
if [[ "$SKIP_H2GO" -eq 0 ]]; then
  H2GO_TARGET="${H2GO_BIN_DIR}/h2go"
  if [[ ( ! -x "$H2GO_TARGET" || "$FORCE" -eq 1 || "$REFRESH" -eq 0 ) ]] && command -v go >/dev/null 2>&1; then
    H2GO_SRC=""
    H2GO_TMP=""
    if [[ -n "${REPO_PATHS[cine-harness2go]:-}" && -d "${REPO_PATHS[cine-harness2go]}/cmd/h2go" ]]; then
      H2GO_SRC="${REPO_PATHS[cine-harness2go]}"
    elif [[ -d "/tmp/cine-gemvm-repos/cine-harness2go/cmd/h2go" ]]; then
      H2GO_SRC="/tmp/cine-gemvm-repos/cine-harness2go"
    elif [[ -f "/tmp/cine-bundles/cine-harness2go.bundle" ]]; then
      H2GO_TMP="$(mktemp -d /tmp/cine-h2go-src.XXXXXX)"
      if git clone -q /tmp/cine-bundles/cine-harness2go.bundle "$H2GO_TMP" >/dev/null 2>&1; then
        H2GO_SRC="$H2GO_TMP"
      fi
    fi
    if [[ -n "$H2GO_SRC" && -d "${H2GO_SRC}/cmd/h2go" ]]; then
      log "Building h2go CLI + cine-mcp server into ${H2GO_TARGET}..."
      if ( cd "$H2GO_SRC" && GOWORK=off go build -o "$H2GO_TARGET" ./cmd/h2go ); then
        log "Built h2go CLI: ${H2GO_TARGET}"
      else
        warn "Failed to build h2go from ${H2GO_SRC} (check Go version / GOPROXY)"
      fi
    fi
    [[ -n "$H2GO_TMP" ]] && rm -rf "$H2GO_TMP"
  fi


  cat << 'H2GO_VM_EOF' > "${H2GO_BIN_DIR}/h2go-vm"
#!/usr/bin/env bash
# h2go-vm — Pure-Go GemVM lifecycle & intelligence wrapper (`h2go vm ...`).
# Installed in /tmp/h2go/bin/h2go-vm by spannercg-omni-boot-gemvm.sh.
set -euo pipefail
SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
_latest_go_bin="$(ls -d /home/spark/go*/go/bin 2>/dev/null | sort -V | tail -n 1 || true)"
if [[ -n "$_latest_go_bin" && -x "$_latest_go_bin/go" ]]; then
  export PATH="${SELF_DIR}:/tmp/h2go/bin:${_latest_go_bin}:${PATH}"
elif [[ -x /home/spark/sdk/go/bin/go ]]; then
  export PATH="${SELF_DIR}:/tmp/h2go/bin:/home/spark/sdk/go/bin:${PATH}"
else
  export PATH="${SELF_DIR}:/tmp/h2go/bin:${PATH}"
fi
unset _latest_go_bin
if [[ -d /home/spark ]]; then
  mkdir -p /home/spark/gotmp
  export GOTMPDIR="${GOTMPDIR:-/home/spark/gotmp}"
  export TMPDIR="${TMPDIR:-/home/spark/gotmp}"
fi
export GOPRIVATE="${GOPRIVATE:-github.com/bdkaizer/*}"
export GONOSUMDB="${GONOSUMDB:-github.com/bdkaizer/*}"
export GOWORK="${GOWORK:-off}"
if [[ -z "${GOSMT_Z3:-}" && -f "$(dirname "${SELF_DIR}")/z3.env" ]]; then
  # shellcheck disable=SC1091
  source "$(dirname "${SELF_DIR}")/z3.env"
fi
exec "${SELF_DIR}/h2go" vm "$@"
H2GO_VM_EOF
  chmod 0755 "${H2GO_BIN_DIR}/h2go-vm"
  log "Installed h2go-vm CLI wrapper: ${H2GO_BIN_DIR}/h2go-vm"
fi

# ---------------------------------------------------------------------------
# Step 9: Offline private `github.com/bdkaizer/*` GOMODCACHE hydration
# Uses `go mod edit -json` + in-memory `GIT_CONFIG_COUNT` (zero ~/.gitconfig edits)
# ---------------------------------------------------------------------------
hydrate_private_gomodcache() {
  command -v go >/dev/null 2>&1 || return 0
  command -v python3 >/dev/null 2>&1 || return 0

  declare -A seen_deps=()
  for rname in $(printf '%s\n' "${!REPO_PATHS[@]}" | sort); do
    local rdir="${REPO_PATHS[$rname]}"
    [[ -f "${rdir}/go.mod" ]] || continue
    local mod_json
    mod_json="$(cd "$rdir" && GOWORK=off go mod edit -json 2>/dev/null || true)"
    [[ -n "$mod_json" ]] || continue
    while IFS=$'\t' read -r dep_path dep_ver; do
      [[ -n "$dep_path" && -n "$dep_ver" ]] || continue
      seen_deps["${dep_path}@${dep_ver}"]=1
    done < <(printf '%s' "$mod_json" | python3 -c '
import json, sys
try:
    data = json.load(sys.stdin)
except Exception:
    sys.exit(0)
for req in data.get("Require") or []:
    p = req.get("Path", "")
    v = req.get("Version", "")
    if p.startswith("github.com/bdkaizer/") and v:
        print(f"{p}\t{v}")
')
  done

  if [[ ${#seen_deps[@]} -eq 0 ]]; then
    return 0
  fi

  local mod_cache
  mod_cache="$(go env GOMODCACHE 2>/dev/null || true)"
  for dep_spec in $(printf '%s\n' "${!seen_deps[@]}" | sort); do
    local mod_path="${dep_spec%@*}"
    local mod_ver="${dep_spec#*@}"
    local dep_repo="${mod_path#github.com/bdkaizer/}"
    dep_repo="${dep_repo%%/*}"
    if [[ -n "$mod_cache" && -d "${mod_cache}/${mod_path}@${mod_ver}" ]]; then
      continue
    fi
    local local_dep="${REPO_PATHS[$dep_repo]:-}"
    if [[ -z "$local_dep" || ! -d "${local_dep}/.git" ]]; then
      warn "Private Go dependency ${dep_spec} has no hydrated local repo for ${dep_repo}; skipping offline cache"
      continue
    fi
    log "Hydrating private Go module ${dep_spec} offline from ${local_dep}..."
    if ! (
      cd /tmp
      GIT_CONFIG_COUNT=3 \
      GIT_CONFIG_KEY_0="url.file://${local_dep}.insteadOf" \
      GIT_CONFIG_VALUE_0="https://github.com/bdkaizer/${dep_repo}.git" \
      GIT_CONFIG_KEY_1="url.file://${local_dep}.insteadOf" \
      GIT_CONFIG_VALUE_1="https://github.com/bdkaizer/${dep_repo}" \
      GIT_CONFIG_KEY_2="protocol.file.allow" \
      GIT_CONFIG_VALUE_2="always" \
      GOPRIVATE="github.com/bdkaizer/*" \
      GONOPROXY="github.com/bdkaizer/*" \
      GONOSUMDB="github.com/bdkaizer/*" \
      GOWORK=off \
      go mod download "${dep_spec}"
    ); then
      warn "Offline go mod download failed for ${dep_spec}"
    fi
  done
}

hydrate_private_gomodcache

# ---------------------------------------------------------------------------
# Step 10: Provision pinned Z3 4.16.0 when gosmt-cmplt is hydrated
# ---------------------------------------------------------------------------
provision_gosmt_z3() {
  [[ "$SKIP_Z3" -eq 0 ]] || return 0
  local gosmt_dir="${REPO_PATHS[gosmt-cmplt]:-}"
  if [[ -z "$gosmt_dir" && -d "/tmp/cine-gemvm-repos/gosmt-cmplt" ]]; then
    gosmt_dir="/tmp/cine-gemvm-repos/gosmt-cmplt"
  fi
  local setup_script="${gosmt_dir}/scripts/setup-z3.sh"
  [[ -n "$gosmt_dir" && -f "$setup_script" ]] || return 0

  local z3_bin=""
  local cand
  for cand in "${GOSMT_Z3_DIR}"/z3-4.16.0-*/bin/z3; do
    if [[ -x "$cand" ]] && "$cand" --version 2>/dev/null | grep -q "4.16.0"; then
      z3_bin="$cand"
      break
    fi
  done

  if [[ -z "$z3_bin" ]]; then
    log "Provisioning pinned Z3 4.16.0 into ${GOSMT_Z3_DIR} via gosmt-cmplt/scripts/setup-z3.sh..."
    if bash "$setup_script" "$GOSMT_Z3_DIR"; then
      for cand in "${GOSMT_Z3_DIR}"/z3-4.16.0-*/bin/z3; do
        if [[ -x "$cand" ]] && "$cand" --version 2>/dev/null | grep -q "4.16.0"; then
          z3_bin="$cand"
          break
        fi
      done
    else
      warn "gosmt-cmplt/scripts/setup-z3.sh failed; continuing without pinned Z3 4.16.0"
      return 0
    fi
  fi

  if [[ -n "$z3_bin" ]]; then
    local z3_root
    z3_root="$(cd "$(dirname "$z3_bin")/.." && pwd)"
    ln -sf "$z3_bin" "${H2GO_BIN_DIR}/z3"
    local z3_env_file="$(dirname "$H2GO_BIN_DIR")/z3.env"
    cat > "${z3_env_file}.tmp.$$" <<EOF
export GOSMT_Z3="${z3_bin}"
export Z3_ROOT="${z3_root}"
EOF
    mv -f "${z3_env_file}.tmp.$$" "$z3_env_file"
    log "Pinned Z3 4.16.0 ready: ${z3_bin} (env: ${z3_env_file})"
    boot_event "BOOT_Z3" "status=ok" "bin=${z3_bin}"
  fi
}

provision_gosmt_z3

# Record warm-boot stamp for <1s subsequent invocations in this VM.
printf '%s\n' "$CURRENT_BOOT_STAMP" > "${BOOT_STAMP_FILE}.tmp.$$" && mv -f "${BOOT_STAMP_FILE}.tmp.$$" "$BOOT_STAMP_FILE"

boot_event "BOOT_DONE" "repos=${#REPO_PATHS[@]}" "graph=${GRAPH_DIR}" "elapsed_s=$(( $(date +%s) - BOOT_START_SEC ))"
BOOT_FINISHED=1

log "GemVM toolchain ready in ${H2GO_BIN_DIR} (boot log: ${BOOT_LOG_FILE}):"
log "  export PATH=\"${H2GO_BIN_DIR}:\$PATH\""
