//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Prints per-function statement coverage and merged uncovered line ranges for
// modified or untracked non-test Go files in the workspace, highlighting
// functions with 0.0% coverage.
func main() {
	changedFiles, err := discoverChangedGoFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: %v\n", err)
		os.Exit(1)
	}
	if len(changedFiles) == 0 {
		fmt.Println("=== cover_changed ===")
		fmt.Println("(no changed non-test Go files)")
		return
	}

	pkgSet := make(map[string]struct{})
	fileSet := make(map[string]bool, len(changedFiles))
	for _, f := range changedFiles {
		fileSet[f] = true
		dir := path.Dir(f)
		if dir == "." {
			pkgSet["./"] = struct{}{}
		} else {
			pkgSet["./"+dir] = struct{}{}
		}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for p := range pkgSet {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	importToRelDir, err := mapImportPaths(pkgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: go list failed: %v\n", err)
		os.Exit(1)
	}

	tmpFile, err := os.CreateTemp("", "cover-changed-*.out")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: create temp profile: %v\n", err)
		os.Exit(1)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer func() { _ = os.Remove(tmpPath) }()

	testArgs := append([]string{"test", "-count=1", "-coverprofile=" + tmpPath}, pkgs...)
	testCmd := exec.Command("go", testArgs...)
	testCmd.Env = append(os.Environ(), "GOWORK=off", "BASH_ENV=")
	testOut, err := testCmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: go test failed:\n%s\n", strings.TrimSpace(string(testOut)))
		os.Exit(1)
	}

	coverCmd := exec.Command("go", "tool", "cover", "-func="+tmpPath)
	coverCmd.Env = append(os.Environ(), "GOWORK=off")
	coverOut, err := coverCmd.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: go tool cover failed:\n%s\n", strings.TrimSpace(string(coverOut)))
		os.Exit(1)
	}

	fmt.Println("=== cover_changed (changed non-test Go files) ===")
	seenFiles := make(map[string]bool)
	var uncovered []string

	sc := bufio.NewScanner(bytes.NewReader(coverOut))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		loc := strings.TrimSuffix(fields[0], ":")
		colon := strings.LastIndex(loc, ":")
		if colon < 0 {
			continue
		}
		pkgAndFile := loc[:colon]
		lineNum := loc[colon+1:]
		funcName := fields[1]
		pct := fields[len(fields)-1]

		relDir, ok := importToRelDir[path.Dir(pkgAndFile)]
		if !ok {
			continue
		}
		relFile := path.Join(relDir, path.Base(pkgAndFile))
		if !fileSet[relFile] {
			continue
		}

		seenFiles[relFile] = true
		tag := ""
		if pct == "0.0%" {
			tag = "  [UNCOVERED]"
			if funcName != "main" {
				uncovered = append(uncovered, fmt.Sprintf("%s:%s %s (%s)", relFile, lineNum, funcName, pct))
			}
		}
		fmt.Printf("%s:%s %s %s%s\n", relFile, lineNum, funcName, pct, tag)
	}

	var missing []string
	for _, f := range changedFiles {
		if !seenFiles[f] {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		fmt.Println("Files with no test coverage data:")
		for _, f := range missing {
			fmt.Printf("  - %s\n", f)
		}
	}

	fmt.Printf("Zero-coverage functions (excluding main): %d\n", len(uncovered))
	for _, u := range uncovered {
		fmt.Printf("  - %s\n", u)
	}

	printUncoveredLines(tmpPath, importToRelDir, fileSet)
}

type coverBlockKey struct {
	file string
	span string
}

type coverBlock struct {
	file      string
	startLine int
	endLine   int
	stmts     int
	count     int
}

func printUncoveredLines(coverPath string, importToRelDir map[string]string, fileSet map[string]bool) {
	data, err := os.ReadFile(coverPath)
	if err != nil {
		return
	}
	blocks := make(map[coverBlockKey]*coverBlock)
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		lastSp := strings.LastIndexByte(line, ' ')
		if lastSp <= 0 {
			continue
		}
		count, err := strconv.Atoi(line[lastSp+1:])
		if err != nil {
			continue
		}
		rest := strings.TrimSpace(line[:lastSp])
		prevSp := strings.LastIndexByte(rest, ' ')
		if prevSp <= 0 {
			continue
		}
		stmts, err := strconv.Atoi(rest[prevSp+1:])
		if err != nil {
			continue
		}
		loc := strings.TrimSpace(rest[:prevSp])
		colon := strings.LastIndexByte(loc, ':')
		if colon <= 0 {
			continue
		}
		pkgAndFile := loc[:colon]
		span := loc[colon+1:]

		relDir, ok := importToRelDir[path.Dir(pkgAndFile)]
		if !ok {
			continue
		}
		relFile := path.Join(relDir, path.Base(pkgAndFile))
		if !fileSet[relFile] {
			continue
		}
		startLine, endLine, ok := parseCoverSpan(span)
		if !ok {
			continue
		}
		key := coverBlockKey{file: relFile, span: span}
		if b, exists := blocks[key]; exists {
			b.count += count
		} else {
			blocks[key] = &coverBlock{
				file:      relFile,
				startLine: startLine,
				endLine:   endLine,
				stmts:     stmts,
				count:     count,
			}
		}
	}

	var missed []*coverBlock
	for _, b := range blocks {
		if b.count == 0 && b.stmts > 0 {
			missed = append(missed, b)
		}
	}
	if len(missed) == 0 {
		fmt.Println("Uncovered lines in changed files: 0")
		return
	}

	sort.Slice(missed, func(i, j int) bool {
		if missed[i].file != missed[j].file {
			return missed[i].file < missed[j].file
		}
		if missed[i].startLine != missed[j].startLine {
			return missed[i].startLine < missed[j].startLine
		}
		return missed[i].endLine < missed[j].endLine
	})

	var merged []coverBlock
	for _, b := range missed {
		if n := len(merged); n > 0 && merged[n-1].file == b.file && b.startLine <= merged[n-1].endLine+1 {
			if b.endLine > merged[n-1].endLine {
				merged[n-1].endLine = b.endLine
			}
			merged[n-1].stmts += b.stmts
			continue
		}
		merged = append(merged, *b)
	}

	const maxRanges = 40
	fmt.Printf("Uncovered lines in changed files (%d ranges):\n", len(merged))
	limit := len(merged)
	if limit > maxRanges {
		limit = maxRanges
	}
	for _, r := range merged[:limit] {
		unit := "stmts"
		if r.stmts == 1 {
			unit = "stmt"
		}
		if r.startLine == r.endLine {
			fmt.Printf("  - %s:%d (%d %s)\n", r.file, r.startLine, r.stmts, unit)
		} else {
			fmt.Printf("  - %s:%d-%d (%d %s)\n", r.file, r.startLine, r.endLine, r.stmts, unit)
		}
	}
	if len(merged) > maxRanges {
		fmt.Printf("  - ... (+%d more uncovered ranges)\n", len(merged)-maxRanges)
	}
}

func parseCoverSpan(span string) (int, int, bool) {
	startPart, endPart, ok := strings.Cut(span, ",")
	if !ok {
		return 0, 0, false
	}
	startStr, _, ok1 := strings.Cut(startPart, ".")
	endStr, _, ok2 := strings.Cut(endPart, ".")
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	startLine, err1 := strconv.Atoi(startStr)
	endLine, err2 := strconv.Atoi(endStr)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return startLine, endLine, true
}

func discoverChangedGoFiles() ([]string, error) {
	cmd := exec.Command("git", "status", "--porcelain", "-uall", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}

	tokens := bytes.Split(out, []byte{0})
	var files []string
	for i := 0; i < len(tokens); i++ {
		entry := string(tokens[i])
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		filePath := filepath.ToSlash(entry[3:])
		// In porcelain -z, rename/copy entries are followed by the source path token.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		if x == 'D' || y == 'D' {
			continue
		}
		if !strings.HasSuffix(filePath, ".go") || strings.HasSuffix(filePath, "_test.go") {
			continue
		}
		if strings.HasPrefix(filePath, ".agents/") {
			continue
		}
		if _, err := os.Stat(filepath.FromSlash(filePath)); err != nil {
			continue
		}
		if hasIgnoreBuildTag(filepath.FromSlash(filePath)) {
			continue
		}
		files = append(files, filePath)
	}
	sort.Strings(files)
	return files, nil
}

func hasIgnoreBuildTag(filePath string) bool {
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	for lines := 0; lines < 10 && sc.Scan(); lines++ {
		t := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(t, "package ") {
			return false
		}
		if t == "//go:build ignore" || t == "// +build ignore" {
			return true
		}
	}
	return false
}

func mapImportPaths(pkgs []string) (map[string]string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	args := append([]string{"list", "-f", "{{.ImportPath}}\t{{.Dir}}"}, pkgs...)
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%v (%s)", err, strings.TrimSpace(string(out)))
	}
	res := make(map[string]string)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 2)
		if len(parts) != 2 {
			continue
		}
		rel, err := filepath.Rel(cwd, parts[1])
		if err != nil {
			continue
		}
		res[parts[0]] = filepath.ToSlash(rel)
	}
	return res, nil
}
