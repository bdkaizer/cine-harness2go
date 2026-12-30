#!/usr/bin/env bash
# spannercg-omni-boot-gemvm.sh — Managed by bdkaizer/cine-harness2go (internal/v3drive)
#
# Gemini Sandbox VM bootstrap for SpannerCG (local SQLite, zero Docker/Omni),
# Go language server MCP (`gopls` + `gopls-mcp` CLI wrapper), `convergence-queue`,
# and `golangci-lint` v2.15.0 — unified into `/tmp/h2go/bin/`.
#
# Designed to run after `connect <repo>+` (`github-vm-sync`) hydrates repositories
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
#   - Installs `/tmp/h2go/bin/gopls` + `/tmp/h2go/bin/gopls-mcp` one-shot CLI wrapper over
#     `gopls mcp` (`diag`, `api`, `refs`, `context`, `search`, `rename`, `workspace`, `vulncheck`)
#
# Usage:
#   bash spannercg-omni-boot-gemvm.sh [options]
#
# Examples:
#   # After github-vm-sync hydrates repos into $WORKDIR and extracts /tmp/cine-bundles:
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
#   --node-version VER            Pin Node 22 version (default: auto-select latest v22.x)
#   --golangci-lint-version VER   Pin golangci-lint v2 version (default: v2.15.0)
#   --gopls-version VER           Pin gopls version (default: v0.25.0)
#   --skip-golangci-lint          Skip installing golangci-lint into /tmp/h2go/bin
#   --skip-gopls                  Skip installing gopls + gopls-mcp into /tmp/h2go/bin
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

UA='Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)'
H2GO_BIN_DIR="${H2GO_BIN_DIR:-${CINE_BIN_DIR:-/tmp/h2go/bin}}"
RUNTIME_DIR="${RUNTIME_DIR:-/tmp/spannercg-runtime}"
RUNTIME_TAR="${RUNTIME_TAR:-}"
GRAPH_DIR="${GRAPH_DIR:-/tmp/cine-graph-all}"
REPOS_DIR="${REPOS_DIR:-}"
BUNDLE_TAR="${BUNDLE_TAR:-}"
SCIP_DIR="${SCIP_DIR:-}"
SCIP_TAR="${SCIP_TAR:-}"
REPOS_FILTER="${REPOS_FILTER:-}"
NODE_VERSION="${NODE_VERSION:-}"
GOLANGCI_LINT_VERSION="${GOLANGCI_LINT_VERSION:-v2.15.0}"
GOPLS_VERSION="${GOPLS_VERSION:-v0.25.0}"
SKIP_GOLANGCI_LINT=0
SKIP_GOPLS=0
PER_REPO=0
REFRESH=0

log()  { printf '[h2go-gemvm] %s\n' "$*"; }
warn() { printf '[h2go-gemvm] WARN: %s\n' "$*" >&2; }
die()  { printf '[h2go-gemvm] ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,66p' "$0" | sed 's/^# \{0,1\}//'
  exit 0
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repos-dir)              REPOS_DIR="$2"; shift 2 ;;
    --bundle)                 BUNDLE_TAR="$2"; shift 2 ;;
    --scip-dir)               SCIP_DIR="$2"; shift 2 ;;
    --scip-tar)               SCIP_TAR="$2"; shift 2 ;;
    --repos)                  REPOS_FILTER="$2"; shift 2 ;;
    --bin-dir)                H2GO_BIN_DIR="$2"; shift 2 ;;
    --runtime-dir)            RUNTIME_DIR="$2"; shift 2 ;;
    --runtime-tar)            RUNTIME_TAR="$2"; shift 2 ;;
    --graph-dir)              GRAPH_DIR="$2"; shift 2 ;;
    --per-repo)               PER_REPO=1; shift ;;
    --refresh)                REFRESH=1; shift ;;
    --node-version)           NODE_VERSION="$2"; shift 2 ;;
    --golangci-lint-version)  GOLANGCI_LINT_VERSION="$2"; shift 2 ;;
    --gopls-version)          GOPLS_VERSION="$2"; shift 2 ;;
    --skip-golangci-lint)     SKIP_GOLANGCI_LINT=1; shift ;;
    --skip-gopls)             SKIP_GOPLS=1; shift ;;
    -h|--help)                usage ;;
    *)                        die "Unknown option: $1 (use --help)" ;;
  esac
done

mkdir -p "$H2GO_BIN_DIR" "$RUNTIME_DIR/bin"
# Maintain /tmp/cine-bin -> /tmp/h2go/bin symlink for legacy scripts/prompts when using default /tmp/h2go/bin.
if [[ "$H2GO_BIN_DIR" == "/tmp/h2go/bin" && ! -e "/tmp/cine-bin" ]]; then
  ln -s "/tmp/h2go/bin" "/tmp/cine-bin" 2>/dev/null || true
fi

# ---------------------------------------------------------------------------
# Step 1: Bootstrap Node 22 + @google-cloud/spannercg (idempotent, no sudo)
# ---------------------------------------------------------------------------
if [[ -n "$RUNTIME_TAR" && -f "$RUNTIME_TAR" && ! -x "$RUNTIME_DIR/spannercg/node_modules/.bin/spannercg" ]]; then
  log "Extracting pre-built runtime from ${RUNTIME_TAR}..."
  tar -xf "$RUNTIME_TAR" -C "$RUNTIME_DIR"
fi

if [[ ! -x "$RUNTIME_DIR/node/bin/node" ]]; then
  mkdir -p "$RUNTIME_DIR/node"
  if [[ -z "$NODE_VERSION" ]]; then
    NODE_VERSION="$(curl -fsSL -A "$UA" https://nodejs.org/dist/index.json | python3 -c '
import json, sys
for entry in json.load(sys.stdin):
    if entry["version"].startswith("v22."):
        print(entry["version"])
        break
')"
  fi
  [[ -n "$NODE_VERSION" ]] || die "Failed to resolve Node v22.x version"
  log "Installing Node ${NODE_VERSION} (linux-x64) into ${RUNTIME_DIR}/node..."
  curl -fsSL -A "$UA" "https://nodejs.org/dist/${NODE_VERSION}/node-${NODE_VERSION}-linux-x64.tar.xz" \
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
# Step 3: Resolve source repos and optional SCIP archive
# ---------------------------------------------------------------------------
if [[ -n "$SCIP_TAR" && -f "$SCIP_TAR" ]]; then
  SCIP_DIR="${SCIP_DIR:-/tmp/cine-scip}"
  mkdir -p "$SCIP_DIR"
  log "Extracting SCIP archive ${SCIP_TAR} into ${SCIP_DIR}..."
  tar -xf "$SCIP_TAR" -C "$SCIP_DIR"
fi

STAGING_REPOS="/tmp/cine-gemvm-repos"
if [[ -n "$BUNDLE_TAR" && -f "$BUNDLE_TAR" ]]; then
  BUNDLE_STAGE="/tmp/cine-bundles"
  mkdir -p "$BUNDLE_STAGE" "$STAGING_REPOS"
  log "Extracting ${BUNDLE_TAR} into ${BUNDLE_STAGE}..."
  tar -xf "$BUNDLE_TAR" -C "$BUNDLE_STAGE"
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
if [[ ! -x "${H2GO_BIN_DIR}/convergence-queue" ]] && command -v go >/dev/null 2>&1; then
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
# Step 6: Install `golangci-lint` v2 into /tmp/h2go/bin (tarball -> go install)
# ---------------------------------------------------------------------------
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

if [[ "$SKIP_GOLANGCI_LINT" -eq 0 ]]; then
  GL_TARGET="${H2GO_BIN_DIR}/golangci-lint"
  GL_VER="${GOLANGCI_LINT_VERSION}"
  GL_VER_NO_V="${GL_VER#v}"
  GL_SHA256_V2150_AMD64="9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea"

  if golangci_lint_compatible "$GL_TARGET"; then
    log "golangci-lint already ready: $("$GL_TARGET" --version 2>/dev/null)"
  elif command -v golangci-lint >/dev/null 2>&1 && golangci_lint_compatible "$(command -v golangci-lint)"; then
    ln -sf "$(command -v golangci-lint)" "$GL_TARGET"
    log "Linked existing golangci-lint into ${GL_TARGET}: $("$GL_TARGET" --version 2>/dev/null)"
  else
    GL_ARCH=""
    case "$(uname -m)" in
      x86_64|amd64)  GL_ARCH="amd64" ;;
      aarch64|arm64) GL_ARCH="arm64" ;;
    esac
    GL_INSTALLED=0

    # Tier 1: Fast prebuilt GitHub release tarball (with SHA-256 check for pinned v2.15.0 amd64).
    if [[ -n "$GL_ARCH" ]] && command -v curl >/dev/null 2>&1; then
      GL_TMP="$(mktemp -d /tmp/golangci-lint-dl.XXXXXX)"
      GL_TAR="${GL_TMP}/golangci-lint.tar.gz"
      GL_URL="https://github.com/golangci/golangci-lint/releases/download/${GL_VER}/golangci-lint-${GL_VER_NO_V}-linux-${GL_ARCH}.tar.gz"
      log "Installing golangci-lint ${GL_VER} (linux-${GL_ARCH}) from release tarball..."
      if curl -fsSL --max-time 45 -A "$UA" -o "$GL_TAR" "$GL_URL" 2>/dev/null; then
        GL_HASH_OK=1
        if [[ "$GL_VER" == "v2.15.0" && "$GL_ARCH" == "amd64" ]] && command -v sha256sum >/dev/null 2>&1; then
          GOT_HASH="$(sha256sum "$GL_TAR" | awk '{print tolower($1)}')"
          if [[ "$GOT_HASH" != "$GL_SHA256_V2150_AMD64" ]]; then
            warn "golangci-lint tarball SHA-256 mismatch (got ${GOT_HASH}); falling back to go install"
            GL_HASH_OK=0
          fi
        fi
        if [[ "$GL_HASH_OK" -eq 1 ]] && tar -xzf "$GL_TAR" -C "$GL_TMP" 2>/dev/null; then
          GL_CAND="${GL_TMP}/golangci-lint-${GL_VER_NO_V}-linux-${GL_ARCH}/golangci-lint"
          if [[ -f "$GL_CAND" ]]; then
            chmod 0755 "$GL_CAND"
            if golangci_lint_compatible "$GL_CAND"; then
              mv -f "$GL_CAND" "$GL_TARGET"
              GL_INSTALLED=1
              log "Installed golangci-lint via tarball: $("$GL_TARGET" --version 2>/dev/null)"
            else
              warn "Prebuilt golangci-lint ${GL_VER} was built with an older Go toolchain; falling back to go install"
            fi
          fi
        fi
      else
        warn "Failed to download golangci-lint ${GL_VER} tarball; falling back to go install"
      fi
      rm -rf "$GL_TMP"
    fi

    # Tier 2: Build natively via `go install` with the VM's Go toolchain.
    if [[ "$GL_INSTALLED" -eq 0 ]] && command -v go >/dev/null 2>&1 && [[ "${GOPROXY:-}" != "off" ]]; then
      log "Installing golangci-lint ${GL_VER} via go install into ${H2GO_BIN_DIR}..."
      if GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GL_VER}"; then
        if golangci_lint_compatible "$GL_TARGET"; then
          GL_INSTALLED=1
          log "Installed golangci-lint via go install: $("$GL_TARGET" --version 2>/dev/null)"
        fi
      else
        warn "go install golangci-lint@${GL_VER} failed"
      fi
    fi

    if [[ "$GL_INSTALLED" -eq 0 ]]; then
      warn "golangci-lint could not be installed into ${GL_TARGET}"
    fi
  fi

  if [[ -x "$GL_TARGET" && -d "${RUNTIME_DIR}/bin" ]]; then
    ln -sf "$GL_TARGET" "${RUNTIME_DIR}/bin/golangci-lint"
  fi
fi

# ---------------------------------------------------------------------------
# Step 7: Install `gopls` + `gopls-mcp` CLI wrapper into /tmp/h2go/bin
# ---------------------------------------------------------------------------
if [[ "$SKIP_GOPLS" -eq 0 ]]; then
  GOPLS_TARGET="${H2GO_BIN_DIR}/gopls"
  if [[ -x "$GOPLS_TARGET" ]] && "$GOPLS_TARGET" version >/dev/null 2>&1; then
    log "gopls already ready: $("$GOPLS_TARGET" version 2>/dev/null | head -n 1)"
  else
    EXISTING_GOPLS=""
    if command -v gopls >/dev/null 2>&1 && [[ "$(command -v gopls)" != "$GOPLS_TARGET" ]]; then
      EXISTING_GOPLS="$(command -v gopls)"
    else
      for _cand in \
        "$HOME/go/bin/gopls" \
        "$HOME/.local/bin/gopls" \
        /home/spark/go*/go/bin/gopls \
        /home/spark/go*/bin/gopls \
        /home/spark/sdk/go/bin/gopls; do
        if [[ -x "$_cand" ]]; then
          EXISTING_GOPLS="$_cand"
          break
        fi
      done
    fi

    if [[ -n "$EXISTING_GOPLS" ]] && "$EXISTING_GOPLS" mcp -help >/dev/null 2>&1; then
      ln -sf "$EXISTING_GOPLS" "$GOPLS_TARGET"
      log "Linked existing gopls into ${GOPLS_TARGET}: $("$GOPLS_TARGET" version 2>/dev/null | head -n 1)"
    elif command -v go >/dev/null 2>&1 && [[ "${GOPROXY:-}" != "off" ]]; then
      log "Installing golang.org/x/tools/gopls@${GOPLS_VERSION} into ${H2GO_BIN_DIR}..."
      if GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "golang.org/x/tools/gopls@${GOPLS_VERSION}" \
         || GOBIN="$H2GO_BIN_DIR" GOWORK=off go install "golang.org/x/tools/gopls@latest"; then
        log "Installed gopls: $("$GOPLS_TARGET" version 2>/dev/null | head -n 1)"
      else
        warn "go install gopls failed"
      fi
    else
      warn "gopls not found and GOPROXY=off; skipping gopls binary install"
    fi
  fi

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

log "GemVM toolchain ready in ${H2GO_BIN_DIR}:"
log "  export PATH=\"${H2GO_BIN_DIR}:\$PATH\""
