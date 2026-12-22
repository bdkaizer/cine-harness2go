//go:build ignore

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Prints a compact, deterministic audit of git status (-uall), diffstat,
// untracked file line counts, gofmt -s, GOWORK=off go vet, JSON syntax for
// modified/untracked *.json files, and -race -count=1 tests + <100% function
// coverage & exact uncovered line ranges for modified/new .go files.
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

	fmt.Println("=== changed-pkg race test & coverage (<100% in modified .go) ===")
	pkgSet := make(map[string]struct{})
	modNonTestGo := make(map[string]struct{})
	for _, p := range changedPaths {
		if !strings.HasSuffix(p, ".go") || hasIgnoreBuildTag(p) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(p))
		if dir == "." {
			pkgSet["."] = struct{}{}
		} else {
			pkgSet["./"+dir] = struct{}{}
		}
		if !strings.HasSuffix(p, "_test.go") {
			modNonTestGo[filepath.ToSlash(filepath.Clean(p))] = struct{}{}
		}
	}

	if len(pkgSet) == 0 {
		fmt.Println("(no modified/untracked go files)")
	} else {
		pkgs := make([]string, 0, len(pkgSet))
		for pkg := range pkgSet {
			pkgs = append(pkgs, pkg)
		}
		sort.Strings(pkgs)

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
			} else if !printCoverageSummary(goEnv, coverPath, modNonTestGo) {
				failed = true
			}
		}
	}

	if failed {
		os.Exit(1)
	}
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

func printCoverageSummary(goEnv []string, coverPath string, modNonTestGo map[string]struct{}) bool {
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
	var zeroNonMain int
	var totalLine string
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
		if colon := strings.IndexByte(filePart, ':'); colon >= 0 {
			filePart = filePart[:colon]
		}
		rel := filePart
		if modPath != "" && strings.HasPrefix(rel, modPath+"/") {
			rel = strings.TrimPrefix(rel, modPath+"/")
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if _, ok := modNonTestGo[rel]; ok {
			if pct == "0.0%" {
				line += "  [UNCOVERED]"
				if fields[1] != "main" {
					zeroNonMain++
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
			fmt.Printf("Zero-coverage functions (excluding main): %d\n", zeroNonMain)
			printUncoveredRanges(coverPath, modPath, modNonTestGo)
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

func printUncoveredRanges(coverPath, modPath string, modNonTestGo map[string]struct{}) {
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

	var missed []*coverBlock
	for _, b := range blocks {
		if b.count == 0 && b.stmts > 0 {
			missed = append(missed, b)
		}
	}
	if len(missed) == 0 {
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
