#!/usr/bin/env bash
# spannercg-omni-boot-gemvm.sh — Thin compatibility shim (managed by cine-harness2go/internal/v3drive).
# Unpacks prebuilt static `h2go-linux-amd64.xz` into `/tmp/h2go/bin/h2go` (falling back
# to compiling from `cine-harness2go.bundle` if absent) and execs `h2go vm boot "$@"`.
set -euo pipefail

BOOT_SCRIPT_REV="v4.0-h2go-thin"
H2GO_BIN_DIR="${H2GO_BIN_DIR:-${CINE_BIN_DIR:-/tmp/h2go/bin}}"
H2GO_BIN_ARCHIVE="${H2GO_BIN_ARCHIVE:-}"
FIRST_BUNDLE=""

# Peek at --bin-dir, --h2go-bin, and --bundle without modifying "$@" so all flags forward verbatim.
_args=("$@")
for ((i=0; i<${#_args[@]}; i++)); do
  case "${_args[$i]}" in
    --bin-dir)  H2GO_BIN_DIR="${_args[$((i+1))]:-$H2GO_BIN_DIR}"; i=$((i+1)) ;;
    --h2go-bin) H2GO_BIN_ARCHIVE="${_args[$((i+1))]:-}"; i=$((i+1)) ;;
    --bundle)   [[ -z "$FIRST_BUNDLE" ]] && FIRST_BUNDLE="${_args[$((i+1))]:-}"; i=$((i+1)) ;;
    -h|--help)
      if [[ -x "${H2GO_BIN_DIR}/h2go" ]]; then
        exec "${H2GO_BIN_DIR}/h2go" vm boot --help
      fi
      echo "Usage: spannercg-omni-boot-gemvm.sh [--h2go-bin downloads/h2go-linux-amd64.xz] [h2go vm boot flags...]"
      echo "Unpacks prebuilt h2go into ${H2GO_BIN_DIR}/h2go and delegates to: h2go vm boot"
      exit 0
      ;;
  esac
done

mkdir -p "$H2GO_BIN_DIR"
H2GO_BIN="${H2GO_BIN_DIR}/h2go"
STAMP_FILE="$(dirname "$H2GO_BIN_DIR")/.h2go-bin.sha256"

if [[ -z "$H2GO_BIN_ARCHIVE" && "$(uname -m)" == "x86_64" ]]; then
  for _cand in downloads/h2go-linux-amd64.xz downloads/h2go-linux-amd64.gz downloads/h2go; do
    if [[ -f "$_cand" ]]; then H2GO_BIN_ARCHIVE="$_cand"; break; fi
  done
fi

if [[ -n "$H2GO_BIN_ARCHIVE" && -f "$H2GO_BIN_ARCHIVE" ]]; then
  _sha="$(sha256sum "$H2GO_BIN_ARCHIVE" 2>/dev/null | awk '{print $1}' || stat -c '%s:%Y' "$H2GO_BIN_ARCHIVE")"
  if [[ ! -x "$H2GO_BIN" || "$(cat "$STAMP_FILE" 2>/dev/null || true)" != "$_sha" ]]; then
    _tmp="${H2GO_BIN}.tmp.$$"
    trap 'rm -f "$_tmp"' EXIT
    case "$H2GO_BIN_ARCHIVE" in
      *.xz) xz -dc "$H2GO_BIN_ARCHIVE" > "$_tmp" ;;
      *.gz) gzip -dc "$H2GO_BIN_ARCHIVE" > "$_tmp" ;;
      *)    cp "$H2GO_BIN_ARCHIVE" "$_tmp" ;;
    esac
    chmod 0755 "$_tmp"
    mv -f "$_tmp" "$H2GO_BIN"
    printf '%s\n' "$_sha" > "$STAMP_FILE"
    trap - EXIT
  fi
elif [[ ! -x "$H2GO_BIN" && -n "$FIRST_BUNDLE" && -f "$FIRST_BUNDLE" ]]; then
  # Fallback when prebuilt archive was not downloaded or running on non-x86_64.
  if ! command -v go >/dev/null 2>&1; then
    _go_bin="$(ls -d /home/spark/go*/go/bin 2>/dev/null | sort -V | tail -n 1 || true)"
    [[ -n "$_go_bin" && -x "$_go_bin/go" ]] && export PATH="${_go_bin}:${PATH}"
  fi
  _fb="$(mktemp -d /tmp/h2go-fb.XXXXXX)"
  trap 'rm -rf "$_fb"' EXIT
  tar -xf "$FIRST_BUNDLE" -C "$_fb" cine-harness2go.bundle
  git clone -q "$_fb/cine-harness2go.bundle" "$_fb/src"
  (cd "$_fb/src" && GOWORK=off go build -o "$H2GO_BIN" ./cmd/h2go)
  rm -rf "$_fb"
  trap - EXIT
fi

[[ -x "$H2GO_BIN" ]] || { echo "[h2go-gemvm] ERROR: h2go binary not found (download h2go-linux-amd64.xz into downloads/)" >&2; exit 1; }
exec "$H2GO_BIN" vm boot "$@"
