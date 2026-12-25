//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Prints a compact, deterministic pre-CI audit of git status (-uall), diffstat,
// untracked file line counts, gofmt -s, GOWORK=off go vet, JSON syntax, scoped
// golangci-lint (failing only on touched files), and -race -count=1 tests with
// diff-scoped uncovered line ranges.
func main() {
	failed := false
	goEnv := withEnv(withEnv(os.Environ(), "GOWORK=off"), "BASH_ENV=")

	run := func(title string, env []string, failOnOutput bool, name string, args ...string) {
		fmt.Printf("=== %s ===\n", title)
		cmd := exec.Command(name, args...)
		if env != nil {
			cmd.Env = env
		}
		out, err := cmd.CombinedOutput()
		txt := strings.TrimSpace(string(out))
		if txt != "" {
			fmt.Println(txt)
		}
		if err != nil {
			fmt.Printf("(exit error: %v)\n", err)
			failed = true
		} else if failOnOutput && txt != "" {
			failed = true
		}
	}

	run("git status", nil, false, "git", "status", "--short", "-uall")
	run("git diff --stat", nil, false, "git", "diff", "--stat")

	changedPaths, untrackedPaths := listChangedAndUntrackedFiles()
	untrackedSet := make(map[string]bool, len(untrackedPaths))
	for _, p := range untrackedPaths {
		untrackedSet[p] = true
	}
	if len(untrackedPaths) > 0 {
		fmt.Println("=== untracked files (lines) ===")
		for _, p := range untrackedPaths {
			data, err := os.ReadFile(p)
			if err != nil {
				fmt.Printf("  %s (read error: %v)\n", p, err)
				continue
			}
			lines := bytes.Count(data, []byte{'\n'})
			if len(data) > 0 && data[len(data)-1] != '\n' {
				lines++
			}
			fmt.Printf("  %s | %d lines\n", p, lines)
		}
	}

	run("gofmt -s -l", nil, true, "gofmt", "-s", "-l", ".")
	run("go vet (GOWORK=off)", goEnv, false, "go", "vet", "./...")

	fmt.Println("=== json syntax ===")
	var jsonFiles []string
	for _, p := range changedPaths {
		if strings.HasSuffix(p, ".json") {
			jsonFiles = append(jsonFiles, p)
		}
	}
	if len(jsonFiles) == 0 {
		fmt.Println("(no modified/untracked json files)")
	} else {
		for _, p := range jsonFiles {
			data, err := os.ReadFile(p)
			if err != nil {
				fmt.Printf("FAIL %s: %v\n", p, err)
				failed = true
				continue
			}
			if !json.Valid(data) {
				fmt.Printf("FAIL %s: invalid JSON syntax\n", p)
				failed = true
				continue
			}
			fmt.Printf("OK   %s\n", p)
		}
	}

	pkgSet := make(map[string]struct{})
	touchedGoSet := make(map[string]bool)
	modNonTestGo := make(map[string]struct{})
	var modNonTestList []string
	for _, p := range changedPaths {
		if !strings.HasSuffix(p, ".go") || hasIgnoreBuildTag(p) {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(p))
		touchedGoSet[clean] = true
		dir := filepath.ToSlash(filepath.Dir(clean))
		if dir == "." {
			pkgSet["."] = struct{}{}
		} else {
			pkgSet["./"+dir] = struct{}{}
		}
		if !strings.HasSuffix(clean, "_test.go") {
			modNonTestGo[clean] = struct{}{}
			modNonTestList = append(modNonTestList, clean)
		}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for pkg := range pkgSet {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	sort.Strings(modNonTestList)

	if len(pkgs) > 0 {
		if !runScopedGolangciLint(goEnv, pkgs, touchedGoSet) {
			failed = true
		}
	}

	fmt.Println("=== changed-pkg race test & diff-scoped coverage (changed pkgs only; not full ./...) ===")
	if len(pkgs) == 0 {
		fmt.Println("(no modified/untracked go files)")
	} else {
		diffLines := collectDiffChangedLines(modNonTestList, untrackedSet)
		tmpFile, err := os.CreateTemp("", "diff-summary-cover-*.out")
		if err != nil {
			fmt.Printf("(cover temp file error: %v)\n", err)
			failed = true
		} else {
			coverPath := tmpFile.Name()
			_ = tmpFile.Close()
			defer os.Remove(coverPath)

			args := append([]string{"test", "-race", "-count=1", "-covermode=atomic", "-coverprofile=" + coverPath}, pkgs...)
			testCmd := exec.Command("go", args...)
			testCmd.Env = goEnv
			out, err := testCmd.CombinedOutput()
			txt := strings.TrimSpace(string(out))
			if txt != "" {
				fmt.Println(txt)
			}
			if err != nil {
				fmt.Printf("(exit error: %v)\n", err)
				failed = true
			} else if !printCoverageSummary(goEnv, coverPath, modNonTestGo, untrackedSet, diffLines) {
				failed = true
			}
		}
	}

	if failed {
		os.Exit(1)
	}
}

func runScopedGolangciLint(goEnv, pkgs []string, touchedGoSet map[string]bool) bool {
	fmt.Println("=== scoped golangci-lint (touched .go files) ===")
	lintBin, err := exec.LookPath("golangci-lint")
	if err != nil {
		fmt.Println("(golangci-lint not installed; skipping scoped lint)")
		return true
	}
	args := append([]string{"run"}, pkgs...)
	cmd := exec.Command(lintBin, args...)
	cmd.Env = goEnv
	out, err := cmd.CombinedOutput()
	if err == nil {
		fmt.Println("0 issues in changed packages.")
		return true
	}
	raw := strings.TrimSpace(string(out))
	var touchedDiags []string
	untouchedCount := 0
	nonFileErr := false
	for _, ln := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "^") || strings.HasPrefix(trim, "*") || strings.HasSuffix(trim, "issues:") {
			continue
		}
		fileCol, _, hasCol := strings.Cut(trim, ":")
		if hasCol && strings.HasSuffix(fileCol, ".go") {
			rel := filepath.ToSlash(filepath.Clean(fileCol))
			if touchedGoSet[rel] {
				touchedDiags = append(touchedDiags, trim)
			} else {
				untouchedCount++
			}
		} else if strings.Contains(strings.ToLower(trim), "error") || strings.Contains(strings.ToLower(trim), "failed") {
			nonFileErr = true
			touchedDiags = append(touchedDiags, trim)
		}
	}
	if len(touchedDiags) > 0 || nonFileErr {
		for _, d := range touchedDiags {
			fmt.Println("  " + d)
		}
		if untouchedCount > 0 {
			fmt.Printf("  (ignored %d pre-existing diagnostic(s) in untouched files)\n", untouchedCount)
		}
		return false
	}
	fmt.Printf("0 issues in touched files (ignored %d pre-existing diagnostic(s) in untouched files).\n", untouchedCount)
	return true
}

func withEnv(base []string, kv string) []string {
	key, _, _ := strings.Cut(kv, "=")
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	for _, e := range base {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return append(out, kv)
}

func listChangedAndUntrackedFiles() (allPaths, untracked []string) {
	cmd := exec.Command("git", "status", "--porcelain", "-uall")
	out, err := cmd.Output()
	if err != nil {
		return nil, nil
	}
	seen := make(map[string]struct{})
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if len(line) < 4 {
			continue
		}
		x, y := line[0], line[1]
		if x == 'D' || y == 'D' {
			continue
		}
		p := line[3:]
		if idx := strings.Index(p, " -> "); idx >= 0 {
			p = p[idx+4:]
		}
		p = strings.Trim(p, "\"")
		p = filepath.ToSlash(filepath.Clean(p))
		if p == "" || p == "." || strings.HasPrefix(p, ".agents/") {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		allPaths = append(allPaths, p)
		if x == '?' && y == '?' {
			untracked = append(untracked, p)
		}
	}
	sort.Strings(allPaths)
	sort.Strings(untracked)
	return allPaths, untracked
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

func printCoverageSummary(
	goEnv []string,
	coverPath string,
	modNonTestGo map[string]struct{},
	untrackedSet map[string]bool,
	diffLines map[string]map[int]bool,
) bool {
	modPath := ""
	modCmd := exec.Command("go", "list", "-m")
	modCmd.Env = goEnv
	if b, err := modCmd.Output(); err == nil {
		modPath = strings.TrimSpace(string(b))
	}

	covCmd := exec.Command("go", "tool", "cover", "-func="+coverPath)
	covCmd.Env = goEnv
	out, err := covCmd.CombinedOutput()
	if err != nil {
		fmt.Printf("(cover summary error: %v)\n", err)
		return false
	}

	var lowLines []string
	var touchedZero int
	var untouchedZero int
	var totalLine string
	emptyFuncCache := make(map[string]map[int]bool)
	for _, rawLine := range bytes.Split(out, []byte("\n")) {
		line := strings.TrimSpace(string(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "total:") {
			totalLine = line
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pct := fields[len(fields)-1]
		if pct == "100.0%" {
			continue
		}
		filePart := fields[0]
		lineNum := 0
		if colon := strings.IndexByte(filePart, ':'); colon >= 0 {
			numStr := strings.TrimSuffix(filePart[colon+1:], ":")
			lineNum, _ = strconv.Atoi(numStr)
			filePart = filePart[:colon]
		}
		rel := filePart
		if modPath != "" && strings.HasPrefix(rel, modPath+"/") {
			rel = strings.TrimPrefix(rel, modPath+"/")
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if _, ok := modNonTestGo[rel]; ok {
			if pct == "0.0%" {
				if isEmptyFuncAt(rel, lineNum, emptyFuncCache) {
					continue
				}
				line += "  [UNCOVERED]"
				if fields[1] != "main" {
					if isTouchedLine(rel, lineNum, lineNum+5, untrackedSet, diffLines) {
						touchedZero++
					} else {
						untouchedZero++
					}
				}
			}
			lowLines = append(lowLines, line)
		}
	}

	if len(modNonTestGo) > 0 {
		if len(lowLines) == 0 {
			fmt.Println("all functions in modified .go files are at 100.0% coverage")
		} else {
			for _, l := range lowLines {
				fmt.Println(l)
			}
			fmt.Printf("Zero-coverage functions in touched code (excluding main): %d\n", touchedZero)
			if untouchedZero > 0 {
				fmt.Printf("Pre-existing untouched 0.0%% functions in modified files: %d\n", untouchedZero)
			}
			printUncoveredRanges(coverPath, modPath, modNonTestGo, untrackedSet, diffLines)
		}
	}
	if totalLine != "" {
		fmt.Println(totalLine)
	}
	return true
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

func printUncoveredRanges(
	coverPath, modPath string,
	modNonTestGo map[string]struct{},
	untrackedSet map[string]bool,
	diffLines map[string]map[int]bool,
) {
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
		rel := loc[:colon]
		span := loc[colon+1:]
		if modPath != "" && strings.HasPrefix(rel, modPath+"/") {
			rel = strings.TrimPrefix(rel, modPath+"/")
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if _, ok := modNonTestGo[rel]; !ok {
			continue
		}
		startLine, endLine, ok := parseCoverSpan(span)
		if !ok {
			continue
		}
		key := coverBlockKey{file: rel, span: span}
		if b, exists := blocks[key]; exists {
			b.count += count
		} else {
			blocks[key] = &coverBlock{
				file:      rel,
				startLine: startLine,
				endLine:   endLine,
				stmts:     stmts,
				count:     count,
			}
		}
	}

	var touchedMissed, untouchedMissed []*coverBlock
	for _, b := range blocks {
		if b.count == 0 && b.stmts > 0 {
			if isTouchedLine(b.file, b.startLine, b.endLine, untrackedSet, diffLines) {
				touchedMissed = append(touchedMissed, b)
			} else {
				untouchedMissed = append(untouchedMissed, b)
			}
		}
	}
	touchedMerged := mergeBlocks(touchedMissed)
	untouchedMerged := mergeBlocks(untouchedMissed)
	var multiStmt []coverBlock
	for _, r := range touchedMerged {
		if r.stmts >= 3 {
			multiStmt = append(multiStmt, r)
		}
	}
	sort.Slice(multiStmt, func(i, j int) bool {
		if multiStmt[i].stmts != multiStmt[j].stmts {
			return multiStmt[i].stmts > multiStmt[j].stmts
		}
		if multiStmt[i].file != multiStmt[j].file {
			return multiStmt[i].file < multiStmt[j].file
		}
		return multiStmt[i].startLine < multiStmt[j].startLine
	})
	if len(multiStmt) == 0 {
		fmt.Println("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges: 0")
	} else {
		fmt.Printf("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges (%d):\n", len(multiStmt))
		printRanges(multiStmt, 25, true)
	}
	if len(touchedMerged) == 0 {
		fmt.Println("Uncovered DIFF-CHANGED lines: 0")
	} else {
		fmt.Printf("Uncovered DIFF-CHANGED lines (%d ranges):\n", len(touchedMerged))
		printRanges(touchedMerged, 50, true)
	}
	if len(untouchedMerged) > 0 {
		fmt.Printf("Pre-existing untouched uncovered ranges in modified files: %d (showing up to 10):\n", len(untouchedMerged))
		printRanges(untouchedMerged, 10, false)
	}
}

func mergeBlocks(missed []*coverBlock) []coverBlock {
	if len(missed) == 0 {
		return nil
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
	return merged
}

func printRanges(merged []coverBlock, maxRanges int, showSnippet bool) {
	limit := len(merged)
	if limit > maxRanges {
		limit = maxRanges
	}
	var fileLines map[string][]string
	if showSnippet {
		fileLines = make(map[string][]string)
	}
	for _, r := range merged[:limit] {
		unit := "stmts"
		if r.stmts == 1 {
			unit = "stmt"
		}
		snip := ""
		if showSnippet {
			if s := snippetForRange(fileLines, r.file, r.startLine, r.endLine); s != "" {
				snip = "  | " + s
			}
		}
		if r.startLine == r.endLine {
			fmt.Printf("  - %s:%d (%d %s)%s\n", r.file, r.startLine, r.stmts, unit, snip)
		} else {
			fmt.Printf("  - %s:%d-%d (%d %s)%s\n", r.file, r.startLine, r.endLine, r.stmts, unit, snip)
		}
	}
	if len(merged) > maxRanges {
		fmt.Printf("  - ... (+%d more ranges)\n", len(merged)-maxRanges)
	}
}

func snippetForRange(cache map[string][]string, file string, startLine, endLine int) string {
	lines, ok := cache[file]
	if !ok {
		data, err := os.ReadFile(filepath.FromSlash(file))
		if err != nil {
			cache[file] = nil
			return ""
		}
		lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		cache[file] = lines
	}
	if len(lines) == 0 || startLine < 1 || startLine > len(lines) {
		return ""
	}
	body := ""
	for ln := startLine; ln <= endLine && ln <= len(lines); ln++ {
		t := strings.TrimSpace(lines[ln-1])
		if t == "" || t == "{" || t == "}" || strings.HasPrefix(t, "//") {
			continue
		}
		body = t
		break
	}
	if startLine > 1 && !strings.HasSuffix(body, "{") && !strings.HasPrefix(body, "if ") &&
		!strings.HasPrefix(body, "case ") && !strings.HasPrefix(body, "default:") && !strings.HasPrefix(body, "else") {
		prev := strings.TrimSpace(lines[startLine-2])
		if strings.HasSuffix(prev, "{") || strings.HasSuffix(prev, ":") {
			if body == "" {
				body = prev
			} else {
				body = prev + " " + body
			}
		}
	}
	if body == "" {
		body = strings.TrimSpace(lines[startLine-1])
	}
	body = strings.Join(strings.Fields(body), " ")
	runes := []rune(body)
	if len(runes) > 96 {
		body = string(runes[:93]) + "..."
	}
	return body
}

func isEmptyFuncAt(filePath string, lineNum int, cache map[string]map[int]bool) bool {
	m, ok := cache[filePath]
	if !ok {
		m = make(map[int]bool)
		cache[filePath] = m
		fset := token.NewFileSet()
		if f, err := parser.ParseFile(fset, filepath.FromSlash(filePath), nil, 0); err == nil {
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil || len(fn.Body.List) != 0 {
					continue
				}
				m[fset.Position(fn.Pos()).Line] = true
				m[fset.Position(fn.Name.Pos()).Line] = true
			}
		}
	}
	return m[lineNum]
}

func isTouchedLine(file string, startLine, endLine int, untrackedSet map[string]bool, diffLines map[string]map[int]bool) bool {
	if untrackedSet[file] {
		return true
	}
	lineSet := diffLines[file]
	if len(lineSet) == 0 {
		return false
	}
	for ln := startLine; ln <= endLine; ln++ {
		if lineSet[ln] {
			return true
		}
	}
	return false
}

func collectDiffChangedLines(files []string, untrackedSet map[string]bool) map[string]map[int]bool {
	res := make(map[string]map[int]bool)
	if err := exec.Command("git", "rev-parse", "--verify", "HEAD").Run(); err != nil {
		for _, f := range files {
			untrackedSet[f] = true
		}
		return res
	}
	args := append([]string{"diff", "--unified=0", "--no-color", "HEAD", "--"}, files...)
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return res
	}
	curFile := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		ln := sc.Text()
		if strings.HasPrefix(ln, "+++ ") {
			target := strings.TrimSpace(strings.TrimPrefix(ln, "+++ "))
			target = strings.TrimPrefix(target, "b/")
			if target == "/dev/null" {
				curFile = ""
				continue
			}
			curFile = filepath.ToSlash(filepath.Clean(target))
			continue
		}
		if curFile == "" || !strings.HasPrefix(ln, "@@ ") {
			continue
		}
		plusIdx := strings.Index(ln, " +")
		if plusIdx < 0 {
			continue
		}
		rest := ln[plusIdx+2:]
		endAt := strings.IndexByte(rest, ' ')
		if endAt >= 0 {
			rest = rest[:endAt]
		}
		startStr, countStr, hasComma := strings.Cut(rest, ",")
		startLine, err1 := strconv.Atoi(startStr)
		if err1 != nil {
			continue
		}
		count := 1
		if hasComma {
			c, err2 := strconv.Atoi(countStr)
			if err2 != nil {
				continue
			}
			count = c
		}
		if count <= 0 {
			continue
		}
		if res[curFile] == nil {
			res[curFile] = make(map[int]bool)
		}
		for l := startLine; l < startLine+count; l++ {
			res[curFile][l] = true
		}
	}
	return res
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
