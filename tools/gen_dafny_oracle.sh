#!/usr/bin/env bash
# Generate build-tagged (`//go:build oracle`) Go reference kernels from spec/dafny/*.dfy.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_PARENT="$(mktemp -d)"
SHIM_DIR="$(mktemp -d)"
trap 'rm -rf "$OUT_PARENT" "$SHIM_DIR"' EXIT

GOFMT_BIN="$(go env GOROOT)/bin/gofmt"
cat > "$SHIM_DIR/goimports" <<EOF
#!/bin/sh
exec "$GOFMT_BIN" "\$@"
EOF
chmod +x "$SHIM_DIR/goimports"

MOD="github.com/bdkaizer/cine-harness2go/internal/oracle"

PATH="$SHIM_DIR:$PATH" dafny translate go \
  --include-runtime \
  --go-module-name "$MOD" \
  --output "$OUT_PARENT/oracle" \
  "$ROOT/spec/dafny/KernelsTest.dfy"

GEN_DIR="$OUT_PARENT/oracle-go"
rm -f "$GEN_DIR/oracle.go" "$GEN_DIR/oracle-go.dtr"

# Rewrite Dafny runtime self-imports into module-relative paths and prepend `//go:build oracle`.
while IFS= read -r -d '' gofile; do
  sed -i \
    -e "s|\"dafny\"|\"$MOD/dafny\"|g" \
    -e "s|\"System_\"|\"$MOD/System_\"|g" \
    "$gofile"
  tmp="$gofile.tagged"
  {
    printf '//go:build oracle\n\n'
    cat "$gofile"
  } > "$tmp"
  mv "$tmp" "$gofile"
done < <(find "$GEN_DIR" -name '*.go' -print0)

rm -rf "$ROOT/internal/oracle"
mkdir -p "$ROOT/internal/oracle"
cp -R "$GEN_DIR"/* "$ROOT/internal/oracle/"
echo "Generated //go:build oracle packages under internal/oracle/"
