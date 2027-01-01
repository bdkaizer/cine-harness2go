#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

export GOPRIVATE="${GOPRIVATE:-github.com/bdkaizer/*}"
export GOWORK="${GOWORK:-off}"

COVER_FILE="$(mktemp "${TMPDIR:-/tmp}/cine-harness2go-cover.XXXXXX")"
DAFNY_OUT="$(mktemp -d "${TMPDIR:-/tmp}/cine-harness2go-dafny.XXXXXX")"
cleanup() {
  rm -f "$COVER_FILE"
  rm -rf "$DAFNY_OUT"
}
trap cleanup EXIT

echo "==> Checking Go formatting (gofmt -s)"
unformatted="$(find . \
  -path './.git' -prune -o \
  -path './internal/oracle' -prune -o \
  -path './runs' -prune -o \
  -name '*.go' -print0 | xargs -0 -r gofmt -s -l)"
if [ -n "$unformatted" ]; then
  echo "ERROR: Unformatted Go files detected (run 'gofmt -s -w .'):" >&2
  echo "$unformatted" >&2
  exit 1
fi

echo "==> Auditing Workflow v3 embedded assets, shell syntax, and docs parity"
for sh_asset in internal/v3drive/assets/gemvm/*.sh internal/v3drive/assets/gram/*.sh tools/*.sh; do
  [ -f "$sh_asset" ] || continue
  bash -n "$sh_asset"
  if LC_ALL=C grep -q $'\r' "$sh_asset"; then
    echo "ERROR: CRLF line endings detected in $sh_asset" >&2
    exit 1
  fi
done
cmp -s docs/v3/WORKFLOW_V3_REFERENCE.md internal/v3drive/assets/docs/WORKFLOW_V3_REFERENCE.md || {
  echo "ERROR: docs/v3/WORKFLOW_V3_REFERENCE.md and internal/v3drive/assets/docs/WORKFLOW_V3_REFERENCE.md drifted" >&2
  exit 1
}
cmp -s docs/v3/WSL2_AND_GEMVM_SETUP.md internal/v3drive/assets/docs/WSL2_AND_GEMVM_SETUP.md || {
  echo "ERROR: docs/v3/WSL2_AND_GEMVM_SETUP.md and internal/v3drive/assets/docs/WSL2_AND_GEMVM_SETUP.md drifted" >&2
  exit 1
}
cmp -s docs/v3/h2go-connect.md internal/v3drive/assets/gemvm/h2go-connect.md || {
  echo "ERROR: docs/v3/h2go-connect.md and internal/v3drive/assets/gemvm/h2go-connect.md drifted" >&2
  exit 1
}
cmp -s docs/v3/SKILL.md internal/v3drive/assets/gemvm/SKILL.md || {
  echo "ERROR: docs/v3/SKILL.md and internal/v3drive/assets/gemvm/SKILL.md drifted" >&2
  exit 1
}

echo "==> Verifying Go modules & running go build ./..."
go mod verify
go build ./...

echo "==> Running go vet ./..."
go vet ./...

echo "==> Running go test -race with coverage ./..."
go test -race -covermode=atomic -coverprofile="$COVER_FILE" ./...

echo "==> Coverage summary"
go tool cover -func="$COVER_FILE" | tail -n 1

if [ "${SKIP_ORACLE:-0}" != "1" ] && [ -d internal/oracle ]; then
  echo "==> Running Dafny differential oracle tests (-tags oracle)"
  go test -tags oracle ./...
fi

if [ "${SKIP_QUINT:-0}" != "1" ] && [ -d spec/quint ]; then
  if [ -f spec/quint/check_answer_free_lint.py ]; then
    echo "==> Running Quint answer-free structural lint"
    python3 spec/quint/check_answer_free_lint.py
  fi
  if command -v quint >/dev/null 2>&1; then
    QUINT_BACKEND_ARGS=()
    if ! ls "${HOME:-/nonexistent}/.quint/rust-evaluator-"* >/dev/null 2>&1; then
      QUINT_BACKEND_ARGS=(--backend=typescript)
    fi
    echo "==> Running Quint typecheck & tests"
    quint typecheck spec/quint/harness2_test.qnt
    quint test "${QUINT_BACKEND_ARGS[@]}" spec/quint/harness2_test.qnt
    echo "==> Simulating Quint broker/lease invariants (spec/quint/broker.qnt)"
    quint run "${QUINT_BACKEND_ARGS[@]}" --invariant=Inv --max-samples=2000 --max-steps=25 --seed=0x1 spec/quint/broker.qnt
  else
    echo "==> quint not found; skipping Quint typecheck/tests"
  fi
fi

if [ "${SKIP_LEAN:-0}" != "1" ] && [ -d spec/lean ]; then
  echo "==> Auditing Lean 4 spec hygiene"
  python3 - << 'PY'
import os
import re
import sys

def is_lean_ident_char(c: str) -> bool:
    return bool(c) and (c.isalnum() or c in "_'?!")

def match_lean_char_literal(src: str, i: int) -> int:
    n = len(src)
    if i >= n or src[i] != "'":
        return 0
    if i > 0 and is_lean_ident_char(src[i - 1]):
        return 0
    if i + 2 >= n:
        return 0
    nxt = src[i + 1]
    if nxt == "\\":
        if i + 2 >= n:
            return 0
        esc = src[i + 2]
        if esc == "x" and i + 5 < n and src[i + 5] == "'" and all(c in "0123456789abcdefABCDEF" for c in src[i + 3 : i + 5]):
            return 6
        if esc == "u" and i + 7 < n and src[i + 7] == "'" and all(c in "0123456789abcdefABCDEF" for c in src[i + 3 : i + 7]):
            return 8
        if i + 3 < n and src[i + 3] == "'":
            return 4
        return 0
    if nxt != "'" and nxt != "\n" and src[i + 2] == "'":
        return 3
    return 0

def strip_lean_comments_and_strings(src: str) -> str:
    out = []
    i, n = 0, len(src)
    depth = 0
    while i < n:
        ch = src[i]
        nxt = src[i + 1] if i + 1 < n else ""
        if depth > 0:
            if ch == "/" and nxt == "-":
                depth += 1
                i += 2
            elif ch == "-" and nxt == "/":
                depth -= 1
                i += 2
            else:
                if ch == "\n":
                    out.append("\n")
                i += 1
            continue
        if ch == "-" and nxt == "-":
            while i < n and src[i] != "\n":
                i += 1
            continue
        if ch == "/" and nxt == "-":
            depth = 1
            i += 2
            continue
        if ch == "r" and (i == 0 or not is_lean_ident_char(src[i - 1])):
            j = i + 1
            while j < n and src[j] == "#":
                j += 1
            hashes = j - (i + 1)
            if hashes > 0 and j < n and src[j] == '"':
                out.append(" ")
                i = j + 1
                closing = '"' + ("#" * hashes)
                end_idx = src.find(closing, i)
                if end_idx < 0:
                    raise ValueError("unterminated Lean raw string literal")
                newlines = src.count("\n", i, end_idx)
                if newlines:
                    out.append("\n" * newlines)
                i = end_idx + len(closing)
                continue
        char_len = match_lean_char_literal(src, i)
        if char_len > 0:
            out.append(" " * char_len)
            i += char_len
            continue
        if ch == '"':
            out.append(" ")
            i += 1
            closed = False
            while i < n:
                if src[i] == "\\" and i + 1 < n:
                    if src[i + 1] == "\n":
                        out.append("\n")
                    i += 2
                    continue
                if src[i] == '"':
                    i += 1
                    closed = True
                    break
                if src[i] == "\n":
                    out.append("\n")
                i += 1
            if not closed:
                raise ValueError("unterminated Lean string literal")
            continue
        out.append(ch)
        i += 1
    if depth != 0:
        raise ValueError("unterminated Lean block comment")
    return "".join(out)

forbidden = re.compile(r"\b(sorry|sorryAx|admit|axiom|unsafe|implemented_by|extern)\b")
checked = 0
for root, dirnames, filenames in os.walk(os.path.join("spec", "lean")):
    if ".lake" in dirnames:
        dirnames.remove(".lake")
    for name in sorted(filenames):
        if not name.endswith(".lean") or name == "lakefile.lean":
            continue
        path = os.path.join(root, name)
        checked += 1
        with open(path, encoding="utf-8") as f:
            cleaned = strip_lean_comments_and_strings(f.read())
        for lineno, line in enumerate(cleaned.splitlines(), start=1):
            m = forbidden.search(line)
            if m:
                sys.exit(f"ERROR: {path}:{lineno}: forbidden Lean escape hatch '{m.group(1)}'")
if checked == 0:
    sys.exit("ERROR: spec/lean must contain at least one .lean specification file")
print(f"OK: audited {checked} Lean 4 spec files (zero escape hatches).")
PY

  LAKE_BIN=""
  if command -v lake >/dev/null 2>&1; then
    LAKE_BIN="lake"
  elif [ -n "${HOME:-}" ] && [ -x "${HOME}/.elan/bin/lake" ]; then
    LAKE_BIN="${HOME}/.elan/bin/lake"
  fi
  if [ -n "$LAKE_BIN" ]; then
    echo "==> Building Lean 4 proofs ($LAKE_BIN build)"
    (cd spec/lean && "$LAKE_BIN" build)
  else
    echo "==> lake not found; skipping Lean 4 proof build"
  fi
fi

if [ "${SKIP_DAFNY:-0}" != "1" ] && [ -d spec/dafny ]; then
  echo "==> Auditing Dafny spec hygiene"
  python3 - << 'PY'
import glob
import os
import re
import sys

def strip_dafny(src: str) -> str:
    out, i, n = [], 0, len(src)
    while i < n:
        if src.startswith("//", i):
            j = src.find("\n", i)
            i = n if j < 0 else j
        elif src.startswith("/*", i):
            depth, i = 1, i + 2
            while i < n and depth:
                if src.startswith("/*", i):
                    depth, i = depth + 1, i + 2
                elif src.startswith("*/", i):
                    depth, i = depth - 1, i + 2
                else:
                    if src[i] == "\n":
                        out.append("\n")
                    i += 1
            if depth:
                raise ValueError("unterminated block comment")
            out.append(" ")
        elif src.startswith('@"', i):
            i += 2
            closed = False
            while i < n:
                if src[i] == '"':
                    if i + 1 < n and src[i + 1] == '"':
                        i += 2
                        continue
                    i += 1
                    closed = True
                    break
                if src[i] == "\n":
                    out.append("\n")
                i += 1
            if not closed:
                raise ValueError("unterminated verbatim string literal")
            out.append('""')
        elif src[i] == '"':
            i += 1
            closed = False
            while i < n:
                if src[i] == "\\":
                    if i + 1 >= n:
                        raise ValueError("unterminated string escape")
                    if src[i + 1] == "\n":
                        out.append("\n")
                    i += 2
                    continue
                if src[i] == '"':
                    i += 1
                    closed = True
                    break
                if src[i] == "\n":
                    out.append("\n")
                i += 1
            if not closed:
                raise ValueError("unterminated string literal")
            out.append('""')
        elif src[i].isalpha() or src[i] in "_?":
            j = i + 1
            while j < n and (src[j].isalnum() or src[j] in "_?'"):
                j += 1
            out.append(src[i:j])
            i = j
        elif src[i] == "'":
            i += 1
            closed = False
            while i < n:
                if src[i] == "\\":
                    if i + 1 >= n:
                        raise ValueError("unterminated character escape")
                    i += 2
                    continue
                if src[i] == "'":
                    i += 1
                    closed = True
                    break
                if src[i] == "\n":
                    out.append("\n")
                i += 1
            if not closed:
                raise ValueError("unterminated character literal")
            out.append("''")
        else:
            out.append(src[i])
            i += 1
    return "".join(out)

heap_label_re = re.compile(r"\b(?:old|fresh|allocated|unchanged)\s*@[A-Za-z_?][A-Za-z0-9_?']*")
# Verified kernel files allow {:trigger ...} hints but forbid all other attributes, assume, expect, decreases *, or @Attribute.
forbidden_kernel = re.compile(r"(\{:(?!\s*trigger\b)|\bassume\b|\bexpect\b|\bdecreases\s*\*|@)")
# Executable *Test.dfy suites may also use {:test} and expect, but never verification escape hatches.
forbidden_test = re.compile(r"(\{:(?!\s*(?:trigger|test)\b)|\bassume\b|\bdecreases\s*\*|@)")

files = sorted(glob.glob(os.path.join("spec", "dafny", "**", "*.dfy"), recursive=True))
if not files:
    sys.exit("ERROR: spec/dafny must contain at least one .dfy specification file")
for path in files:
    with open(path, encoding="utf-8") as f:
        try:
            cleaned = strip_dafny(f.read())
        except ValueError as exc:
            sys.exit(f"ERROR: {path}: {exc}")
    masked = heap_label_re.sub(lambda m: "\n" * m.group(0).count("\n"), cleaned)
    pattern = forbidden_test if os.path.basename(path).endswith("Test.dfy") else forbidden_kernel
    m = pattern.search(masked)
    if m:
        lineno = masked.count("\n", 0, m.start()) + 1
        sys.exit(f"ERROR: {path}:{lineno}: forbidden Dafny escape hatch '{m.group(1)}'")
print(f"OK: audited {len(files)} Dafny spec files (zero escape hatches).")
PY

  DAFNY_BIN=""
  if command -v dafny >/dev/null 2>&1; then
    DAFNY_BIN="dafny"
  elif [ -x .tools/dafny/dafny ]; then
    DAFNY_BIN="$ROOT/.tools/dafny/dafny"
  fi
  if [ -n "$DAFNY_BIN" ]; then
    echo "==> Verifying Dafny specs ($DAFNY_BIN verify & test)"
    "$DAFNY_BIN" verify spec/dafny/*.dfy
    if [ -f spec/dafny/KernelsTest.dfy ]; then
      "$DAFNY_BIN" test --output "$DAFNY_OUT/KernelsTest" spec/dafny/KernelsTest.dfy
    fi
  else
    echo "==> dafny not found; skipping Dafny verification"
  fi
fi

if [ -f docs/review-tracks.json ] && [ -f docs/CODE_REVIEW_PROMPTS.md ]; then
  echo "==> Validating docs/review-tracks.json review catalog"
  python3 - << 'PY'
import json
import sys

with open("docs/review-tracks.json", encoding="utf-8") as f:
    data = json.load(f)
if data.get("schema_version") != 1:
    sys.exit(f"ERROR: docs/review-tracks.json schema_version must be 1, got {data.get('schema_version')!r}")
tracks = data.get("tracks")
if not isinstance(tracks, list) or not tracks:
    sys.exit("ERROR: docs/review-tracks.json must contain a non-empty tracks array")
seen_ids, seen_slugs = set(), set()
for idx, t in enumerate(tracks):
    tid, slug, name, model = t.get("id"), t.get("slug", ""), t.get("name", ""), t.get("model_pass1", "")
    if isinstance(tid, bool) or not isinstance(tid, int) or tid <= 0 or tid in seen_ids:
        sys.exit(f"ERROR: docs/review-tracks.json tracks[{idx}] has invalid or duplicate id {tid!r}")
    if not isinstance(slug, str) or not slug or slug in seen_slugs:
        sys.exit(f"ERROR: docs/review-tracks.json tracks[{idx}] has invalid or duplicate slug {slug!r}")
    if not isinstance(name, str) or not name.strip() or not isinstance(model, str) or not model.strip():
        sys.exit(f"ERROR: docs/review-tracks.json tracks[{idx}] has empty name or model_pass1")
    seen_ids.add(tid)
    seen_slugs.add(slug)
PY

  CQ_BIN=""
  if [ -n "${CONVERGENCE_QUEUE_BIN:-}" ] && [ -x "${CONVERGENCE_QUEUE_BIN}" ]; then
    CQ_BIN="${CONVERGENCE_QUEUE_BIN}"
  elif command -v convergence-queue >/dev/null 2>&1; then
    CQ_BIN="convergence-queue"
  elif [ -n "${HOME:-}" ] && [ -x "${HOME}/cine/.bin/convergence-queue" ]; then
    CQ_BIN="${HOME}/cine/.bin/convergence-queue"
  elif [ -x /tmp/h2go/bin/convergence-queue ]; then
    CQ_BIN="/tmp/h2go/bin/convergence-queue"
  elif [ -x /tmp/cine-bin/convergence-queue ]; then
    CQ_BIN="/tmp/cine-bin/convergence-queue"
  elif [ -f /tmp/cine-bundles/cine-tools.bundle ] && command -v go >/dev/null 2>&1; then
    CQ_SRC="$(mktemp -d "${TMPDIR:-/tmp}/cine-tools-cq.XXXXXX")"
    if git clone -q /tmp/cine-bundles/cine-tools.bundle "$CQ_SRC" >/dev/null 2>&1 \
       && mkdir -p /tmp/h2go/bin \
       && (cd "$CQ_SRC" && GOWORK=off go build -o /tmp/h2go/bin/convergence-queue ./cmd/convergence-queue) >/dev/null 2>&1; then
      CQ_BIN="/tmp/h2go/bin/convergence-queue"
    fi
    rm -rf "$CQ_SRC"
  fi
  if [ -n "$CQ_BIN" ]; then
    echo "==> Verifying docs/review-tracks.json against docs/CODE_REVIEW_PROMPTS.md ($CQ_BIN verify)"
    "$CQ_BIN" verify
  else
    echo "==> convergence-queue not found; skipping prompt-heading verification (JSON schema validated only)"
  fi
fi

if [ "${SKIP_LINT:-0}" != "1" ]; then
  GL_BIN=""
  if [ -n "${GOLANGCI_LINT_BIN:-}" ]; then
    if [ -x "${GOLANGCI_LINT_BIN}" ]; then
      GL_BIN="${GOLANGCI_LINT_BIN}"
    else
      echo "ERROR: GOLANGCI_LINT_BIN=${GOLANGCI_LINT_BIN} is not executable" >&2
      exit 1
    fi
  elif command -v golangci-lint >/dev/null 2>&1; then
    GL_BIN="$(command -v golangci-lint)"
  elif [ -n "${HOME:-}" ] && [ -x "${HOME}/.local/bin/golangci-lint" ]; then
    GL_BIN="${HOME}/.local/bin/golangci-lint"
  elif [ -n "${HOME:-}" ] && [ -x "${HOME}/go/bin/golangci-lint" ]; then
    GL_BIN="${HOME}/go/bin/golangci-lint"
  elif [ -x /tmp/h2go/bin/golangci-lint ]; then
    GL_BIN="/tmp/h2go/bin/golangci-lint"
  elif [ -x /tmp/cine-bin/golangci-lint ]; then
    GL_BIN="/tmp/cine-bin/golangci-lint"
  elif { [ -d /tmp/cine-bundles ] || [ "${AUTO_INSTALL_LINT:-0}" = "1" ]; } && [ "${GOPROXY:-}" != "off" ]; then
    GL_VER="${GOLANGCI_LINT_VERSION:-v2.15.0}"
    GL_VER_NO_V="${GL_VER#v}"
    GL_UA='Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)'
    GL_ARCH=""
    case "$(uname -m)" in
      x86_64|amd64)  GL_ARCH="amd64" ;;
      aarch64|arm64) GL_ARCH="arm64" ;;
    esac
    mkdir -p /tmp/h2go/bin
    gl_compat() {
      local b="$1" out hm lm
      [ -x "$b" ] || return 1
      out="$("$b" --version 2>/dev/null || true)"
      [ -n "$out" ] || return 1
      if command -v go >/dev/null 2>&1; then
        hm="$(go env GOVERSION 2>/dev/null | sed -nE 's/^go1\.([0-9]+).*/\1/p')"
        lm="$(printf '%s\n' "$out" | sed -nE 's/.*built with go1\.([0-9]+).*/\1/p')"
        if [ -n "$hm" ] && [ -n "$lm" ] && [ "$lm" -lt "$hm" ]; then
          return 1
        fi
      fi
      return 0
    }
    if [ -n "$GL_ARCH" ] && command -v curl >/dev/null 2>&1; then
      GL_TMP="$(mktemp -d "${TMPDIR:-/tmp}/golangci-lint-dl.XXXXXX")"
      GL_TAR="${GL_TMP}/golangci-lint.tar.gz"
      GL_URL="https://github.com/golangci/golangci-lint/releases/download/${GL_VER}/golangci-lint-${GL_VER_NO_V}-linux-${GL_ARCH}.tar.gz"
      echo "==> Installing golangci-lint ${GL_VER} (linux-${GL_ARCH}) into /tmp/h2go/bin..."
      if curl -fsSL --max-time 45 -A "$GL_UA" -o "$GL_TAR" "$GL_URL" 2>/dev/null; then
        GL_HASH_OK=1
        if [ "$GL_VER" = "v2.15.0" ] && [ "$GL_ARCH" = "amd64" ] && command -v sha256sum >/dev/null 2>&1; then
          GOT_HASH="$(sha256sum "$GL_TAR" | awk '{print tolower($1)}')"
          if [ "$GOT_HASH" != "9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea" ]; then
            GL_HASH_OK=0
          fi
        fi
        if [ "$GL_HASH_OK" -eq 1 ] && tar -xzf "$GL_TAR" -C "$GL_TMP" 2>/dev/null; then
          GL_CAND="${GL_TMP}/golangci-lint-${GL_VER_NO_V}-linux-${GL_ARCH}/golangci-lint"
          if [ -f "$GL_CAND" ]; then
            chmod 0755 "$GL_CAND"
            if gl_compat "$GL_CAND"; then
              mv -f "$GL_CAND" /tmp/h2go/bin/golangci-lint
              GL_BIN="/tmp/h2go/bin/golangci-lint"
            fi
          fi
        fi
      fi
      rm -rf "$GL_TMP"
    fi
    if [ -z "$GL_BIN" ] && command -v go >/dev/null 2>&1; then
      echo "==> Falling back to go install golangci-lint@${GL_VER} into /tmp/h2go/bin..."
      if GOBIN=/tmp/h2go/bin GOWORK=off go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GL_VER}" >/dev/null 2>&1 && gl_compat /tmp/h2go/bin/golangci-lint; then
        GL_BIN="/tmp/h2go/bin/golangci-lint"
      fi
    fi
  fi
  if [ -n "$GL_BIN" ]; then
    echo "==> Running golangci-lint config verify & run ($GL_BIN)"
    "$GL_BIN" config verify
    "$GL_BIN" run ./...
  elif [ "${REQUIRE_LINT:-0}" = "1" ]; then
    echo "ERROR: golangci-lint not found and REQUIRE_LINT=1" >&2
    exit 1
  else
    echo "==> WARNING: golangci-lint not found; skipping lint check"
  fi
fi

echo "==> All cine-harness2go CI checks passed."
