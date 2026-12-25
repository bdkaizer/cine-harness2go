//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Prints diff-scoped statement coverage and merged uncovered line ranges for
// modified or untracked non-test Go files, prioritizing DIFF-CHANGED lines
// and touched 0.0% functions ahead of pre-existing untouched gaps.
func main() {
	changedFiles, untrackedSet, err := discoverChangedGoFiles()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cover_changed: %v\n", err)
		os.Exit(1)
	}
	if len(changedFiles) == 0 {
		fmt.Println("=== cover_changed ===")
		fmt.Println("(no changed non-test Go files)")
		return
	}

	diffLines := collectDiffChangedLines(changedFiles, untrackedSet)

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
	printPackageCoverageLines(testOut)
	seenFiles := make(map[string]bool)
	funcCache := make(map[string]map[int]funcSpan)
	var touchedZero []string
	var untouchedFuncs int
	var untouchedZero int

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
		lineStr := loc[colon+1:]
		lineNum, _ := strconv.Atoi(lineStr)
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
		sp, hasSpan := lookupFuncSpan(relFile, lineNum, funcCache)
		startLn, endLn := lineNum, lineNum+5
		if hasSpan {
			startLn, endLn = sp.startLine, sp.endLine
		}
		touched := isTouchedLine(relFile, startLn, endLn, untrackedSet, diffLines)
		if !touched {
			untouchedFuncs++
			if pct == "0.0%" && (!hasSpan || !sp.empty) && funcName != "main" {
				untouchedZero++
			}
			continue
		}
		tag := ""
		if pct == "0.0%" {
			if hasSpan && sp.empty {
				tag = "  [EMPTY]"
			} else {
				tag = "  [UNCOVERED]"
				if funcName != "main" {
					touchedZero = append(touchedZero, fmt.Sprintf("%s:%s %s (%s)", relFile, lineStr, funcName, pct))
				}
			}
		}
		fmt.Printf("%s:%s %s %s%s\n", relFile, lineStr, funcName, pct, tag)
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

	fmt.Printf("Zero-coverage functions in touched code (excluding main): %d\n", len(touchedZero))
	for _, u := range touchedZero {
		fmt.Printf("  - %s\n", u)
	}
	if untouchedFuncs > 0 {
		fmt.Printf("Pre-existing untouched functions in modified files: %d (%d at 0.0%%)\n", untouchedFuncs, untouchedZero)
	}

	printUncoveredLines(tmpPath, importToRelDir, fileSet, untrackedSet, diffLines)
}

func printPackageCoverageLines(testOut []byte) {
	var pkgLines []string
	for _, raw := range strings.Split(string(testOut), "\n") {
		ln := strings.TrimSpace(raw)
		if (strings.HasPrefix(ln, "ok\t") || strings.HasPrefix(ln, "ok ") || strings.HasPrefix(ln, "?\t") || strings.HasPrefix(ln, "? ")) &&
			(strings.Contains(ln, "coverage:") || strings.Contains(ln, "[no test files]")) {
			pkgLines = append(pkgLines, ln)
		}
	}
	if len(pkgLines) == 0 {
		return
	}
	fmt.Println("Package statement coverage:")
	for _, ln := range pkgLines {
		fmt.Println("  " + ln)
	}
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

func printUncoveredLines(
	coverPath string,
	importToRelDir map[string]string,
	fileSet map[string]bool,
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

	mainCache := make(map[string][]lineSpan)
	var touchedMissed, untouchedMissed []*coverBlock
	for _, b := range blocks {
		if b.count == 0 && b.stmts > 0 {
			if isTouchedLine(b.file, b.startLine, b.endLine, untrackedSet, diffLines) {
				if isInMainFunc(b.file, b.startLine, b.endLine, mainCache) {
					continue
				}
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
		fmt.Println("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges (excluding main): 0")
	} else {
		fmt.Printf("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges (excluding main) (%d):\n", len(multiStmt))
		printRanges(multiStmt, 25, true)
	}

	if len(touchedMerged) == 0 {
		fmt.Println("Uncovered DIFF-CHANGED lines (excluding main): 0")
	} else {
		fmt.Printf("Uncovered DIFF-CHANGED lines (excluding main) (%d ranges; showing up to 25):\n", len(touchedMerged))
		printRanges(touchedMerged, 25, true)
	}
	if len(untouchedMerged) > 0 {
		fmt.Printf("Pre-existing untouched uncovered ranges in modified files: %d\n", len(untouchedMerged))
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
	if startLine > 1 && !isBlockHeader(body) {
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

func isBlockHeader(line string) bool {
	for _, prefix := range []string{"if ", "for ", "switch ", "select ", "case ", "default:", "else", "func "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

type lineSpan struct {
	start int
	end   int
}

func isInMainFunc(filePath string, startLine, endLine int, cache map[string][]lineSpan) bool {
	spans, ok := cache[filePath]
	if !ok {
		fset := token.NewFileSet()
		if f, err := parser.ParseFile(fset, filepath.FromSlash(filePath), nil, 0); err == nil && f.Name.Name == "main" {
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != "main" || fn.Body == nil {
					continue
				}
				spans = append(spans, lineSpan{
					start: fset.Position(fn.Pos()).Line,
					end:   fset.Position(fn.End()).Line,
				})
			}
		}
		cache[filePath] = spans
	}
	for _, sp := range spans {
		if startLine >= sp.start && endLine <= sp.end {
			return true
		}
	}
	return false
}

type funcSpan struct {
	startLine int
	endLine   int
	empty     bool
}

func lookupFuncSpan(filePath string, lineNum int, cache map[string]map[int]funcSpan) (funcSpan, bool) {
	m, ok := cache[filePath]
	if !ok {
		m = make(map[int]funcSpan)
		cache[filePath] = m
		fset := token.NewFileSet()
		if f, err := parser.ParseFile(fset, filepath.FromSlash(filePath), nil, 0); err == nil {
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				sp := funcSpan{
					startLine: fset.Position(fn.Pos()).Line,
					endLine:   fset.Position(fn.End()).Line,
					empty:     len(fn.Body.List) == 0,
				}
				m[sp.startLine] = sp
				m[fset.Position(fn.Name.Pos()).Line] = sp
			}
		}
	}
	sp, found := m[lineNum]
	return sp, found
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
	// Check unborn HEAD; if HEAD does not exist, treat all changed files as new.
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
		// Format: @@ -oldStart[,oldCount] +newStart[,newCount] @@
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

func discoverChangedGoFiles() ([]string, map[string]bool, error) {
	cmd := exec.Command("git", "status", "--porcelain", "-uall", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("git status: %w", err)
	}

	tokens := bytes.Split(out, []byte{0})
	var files []string
	untracked := make(map[string]bool)
	for i := 0; i < len(tokens); i++ {
		entry := string(tokens[i])
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		filePath := filepath.ToSlash(entry[3:])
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
		if x == '?' && y == '?' {
			untracked[filePath] = true
		}
	}
	sort.Strings(files)
	return files, untracked, nil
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
