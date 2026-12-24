Refactor the `cmd/dock` docs pipeline to produce direct `.pdf` outputs instead of converting compiled PDFs to PostScript (`.ps`) via `pdftops`.

### Required Changes
1. **`cmd/dock/docs.go`**:
   - Switch `docs build`, `docs print`, and `docs publish` default output directories and flag help descriptions from `build/ps` / `.ps` to `build/pdf` / `.pdf`.
   - Rename `buildDocsToPS` to `buildDocsToPDF` and remove the `pdftops` invocation from `compileSingleDoc`.
   - Instead of calling `pdftops`, read the compiled `<workDir>/<jobName>.pdf` produced by `pdflatex` and write `<jobName>.pdf` safely into `outDir` (using `os.OpenRoot(outDir)` / safe root-scoped write so output stems cannot escape `outDir`).
2. **`cmd/dock/main.go` & `cmd/dock/doc.go`**:
   - Update CLI usage text and package doc comments from `.ps` / LaTeX-to-PostScript to `.pdf` / LaTeX-to-PDF.
3. **`scripts/ci.sh`**:
   - Update the docs build check so it only requires `pdflatex` (not `pdftops`) and writes to `$BUILD_DIR/pdf`.
4. **Tests (`cmd/dock/docs_test.go`)**:
   - Update tests to assert `.pdf` outputs, no `pdftops` command execution, and `%PDF-` magic headers in the end-to-end `pdflatex` test (skipping gracefully if `pdflatex` is not installed).

### Verification
Run `go test -race ./cmd/dock/...` and `scripts/ci.sh` (ensuring `gofmt`, `go vet`, and `golangci-lint` pass cleanly).
