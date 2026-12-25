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
// untracked file line counts, gofmt -s, JSON syntax, fast compile check (fail-fast
// before vet/lint/race on compile errors), GOWORK=off go vet, scoped golangci-lint
// (failing only on touched files), -race -count=1 tests with touched-only diff-scoped
// coverage, uncommented ignored-call-result advisories, and a Pass-1 action footer.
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
	var modTestList []string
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
		} else {
			modTestList = append(modTestList, clean)
		}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for pkg := range pkgSet {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	sort.Strings(modNonTestList)
	sort.Strings(modTestList)

	if len(pkgs) > 0 {
		if !runFastCompileCheck(goEnv, pkgs) {
			fmt.Println("(compile failed in changed packages; skipping go vet, golangci-lint, and -race tests)")
			os.Exit(1)
		}
	}

	run("go vet (GOWORK=off)", goEnv, false, "go", "vet", "./...")

	if len(pkgs) > 0 {
		if !runScopedGolangciLint(goEnv, pkgs, touchedGoSet) {
			failed = true
		}
	}

	var (
		covStats            coverageStats
		uncommentedIgnores  []string
		staticAntiPatterns  []staticAPFinding
		staticBlockingCount int
	)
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
			if err != nil && len(txt) > 8192 {
				if summary := extractTestFailureSummary(txt); summary != "" {
					fmt.Println("--- failure summary ---")
					fmt.Println(summary)
					fmt.Println("--- full test output ---")
				}
			}
			if txt != "" {
				fmt.Println(txt)
			}
			if err != nil {
				fmt.Printf("(exit error: %v)\n", err)
				failed = true
			} else {
				var ok bool
				covStats, ok = printCoverageSummary(goEnv, txt, coverPath, modNonTestGo, untrackedSet, diffLines)
				if !ok {
					failed = true
				}
			}
		}

		uncommentedIgnores = findUncommentedDiffIgnores(modNonTestList, untrackedSet, diffLines)
		if len(uncommentedIgnores) > 0 {
			fmt.Printf("=== uncommented ignored-call-result assignments in diff (%d advisory) ===\n", len(uncommentedIgnores))
			for _, item := range uncommentedIgnores {
				fmt.Println("  - " + item)
			}
		}

		staticAntiPatterns = findStaticAntiPatterns(modNonTestList, untrackedSet, diffLines)
		if len(staticAntiPatterns) > 0 {
			fmt.Printf("=== static anti-pattern advisories (%d) ===\n", len(staticAntiPatterns))
			for _, ap := range staticAntiPatterns {
				if ap.severity == "blocking" {
					staticBlockingCount++
				}
				fmt.Printf("  - [%s | %s] %s:%d — %s\n", ap.ruleID, ap.severity, ap.file, ap.line, ap.msg)
			}
		}

		if len(modTestList) > 0 {
			testDiffLines := collectDiffChangedLines(modTestList, untrackedSet)
			bareErrChecks := findBareErrNilChecks(modTestList, untrackedSet, testDiffLines)
			if len(bareErrChecks) > 0 {
				fmt.Printf("=== bare err==nil assertions in touched *_test.go (%d advisory; prefer errors.Is/As or message substring) ===\n", len(bareErrChecks))
				limit := len(bareErrChecks)
				if limit > 10 {
					limit = 10
				}
				for _, item := range bareErrChecks[:limit] {
					fmt.Println("  - " + item)
				}
				if len(bareErrChecks) > limit {
					fmt.Printf("  - ... (+%d more)\n", len(bareErrChecks)-limit)
				}
			}
		}
	}

	if covStats.touchedZero > 0 || covStats.multiStmt > 0 || len(covStats.lowNewPkgs) > 0 || len(uncommentedIgnores) > 0 || staticBlockingCount > 0 {
		fmt.Println("=== PASS-1 ACTION REQUIRED (address before Pass 2) ===")
		if staticBlockingCount > 0 {
			fmt.Printf("  - %d blocking static anti-pattern finding(s) (e.g. AP-01 TOCTOU select/default close): fix before Pass 2.\n", staticBlockingCount)
		}
		if covStats.touchedZero > 0 {
			fmt.Printf("  - %d touched non-main 0.0%% function(s): add tests before Pass 2.\n", covStats.touchedZero)
		}
		if covStats.multiStmt > 0 {
			fmt.Printf("  - %d multi-statement (>=3 stmts) uncovered DIFF-CHANGED range(s) (excluding main): cover testable branches before Pass 2 to avoid a Blocking finding.\n", covStats.multiStmt)
		}
		if len(covStats.lowNewPkgs) > 0 {
			fmt.Printf("  - %d new package(s) below %.1f%% statement coverage (%s): cover testable branches above before Pass 2.\n",
				len(covStats.lowNewPkgs), covStats.minNewPkgCov, strings.Join(covStats.lowNewPkgs, ", "))
		}
		if len(uncommentedIgnores) > 0 {
			fmt.Printf("  - %d uncommented ignored-call-result assignment(s) in diff: handle the error or add a brief inline/preceding comment explaining why it is ignored.\n", len(uncommentedIgnores))
		}
	}

	if failed {
		os.Exit(1)
	}
}

func runFastCompileCheck(goEnv, pkgs []string) bool {
	fmt.Println("=== compile check (changed pkgs, GOWORK=off) ===")
	args := []string{"test", "-vet=off"}
	if trueBin, err := exec.LookPath("true"); err == nil {
		args = append(args, "-exec="+trueBin)
	}
	args = append(args, "-run=^$")
	args = append(args, pkgs...)
	cmd := exec.Command("go", args...)
	cmd.Env = goEnv
	out, err := cmd.CombinedOutput()
	txt := strings.TrimSpace(string(out))
	if err != nil {
		if txt != "" {
			fmt.Println(txt)
		}
		fmt.Printf("(exit error: %v)\n", err)
		return false
	}
	fmt.Println("OK")
	return true
}

func extractTestFailureSummary(txt string) string {
	const maxSummaryLines = 120
	var out []string
	inFailBlock := false
	tailKeep := 0
	for _, raw := range strings.Split(txt, "\n") {
		ln := strings.TrimRight(raw, "\r")
		trim := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(trim, "--- FAIL:"):
			inFailBlock = true
			tailKeep = 0
			out = append(out, ln)
		case strings.HasPrefix(trim, "panic:") || strings.HasPrefix(trim, "fatal error:"):
			inFailBlock = false
			tailKeep = 15
			out = append(out, ln)
		case strings.HasPrefix(trim, "WARNING: DATA RACE"):
			inFailBlock = false
			tailKeep = 20
			out = append(out, ln)
		case strings.HasPrefix(ln, "FAIL\t") || strings.HasPrefix(ln, "FAIL "):
			inFailBlock = false
			tailKeep = 0
			out = append(out, ln)
		case inFailBlock && (strings.HasPrefix(ln, "    ") || strings.HasPrefix(ln, "\t")):
			out = append(out, ln)
		case tailKeep > 0:
			out = append(out, ln)
			tailKeep--
		default:
			inFailBlock = false
		}
		if len(out) >= maxSummaryLines {
			out = append(out, "... (failure summary truncated)")
			break
		}
	}
	return strings.Join(out, "\n")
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

type coverageStats struct {
	touchedZero  int
	multiStmt    int
	lowNewPkgs   []string
	minNewPkgCov float64
}

type funcSpan struct {
	startLine int
	endLine   int
	empty     bool
}

type lineSpan struct {
	start int
	end   int
}

func printCoverageSummary(
	goEnv []string,
	testOutput, coverPath string,
	modNonTestGo map[string]struct{},
	untrackedSet map[string]bool,
	diffLines map[string]map[int]bool,
) (coverageStats, bool) {
	modPath := ""
	modCmd := exec.Command("go", "list", "-m")
	modCmd.Env = goEnv
	if b, err := modCmd.Output(); err == nil {
		modPath = strings.TrimSpace(string(b))
	}
	minNewPkgCov := parseMinNewPkgCov()
	lowNewPkgs, lowNewPkgDirs := findLowCoverageNewPackages(testOutput, modPath, modNonTestGo, minNewPkgCov)

	covCmd := exec.Command("go", "tool", "cover", "-func="+coverPath)
	covCmd.Env = goEnv
	out, err := covCmd.CombinedOutput()
	if err != nil {
		fmt.Printf("(cover summary error: %v)\n", err)
		return coverageStats{}, false
	}

	var touchedLow []string
	var touchedZero []string
	var untouchedPartial int
	var untouchedZero int
	var totalLine string
	funcCache := make(map[string]map[int]funcSpan)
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
		if _, ok := modNonTestGo[rel]; !ok {
			continue
		}
		funcName := fields[1]
		sp, hasSpan := lookupFuncSpan(rel, lineNum, funcCache)
		if hasSpan && sp.empty && pct == "0.0%" {
			continue
		}
		startLn, endLn := lineNum, lineNum+5
		if hasSpan {
			startLn, endLn = sp.startLine, sp.endLine
		}
		touched := isTouchedLine(rel, startLn, endLn, untrackedSet, diffLines)
		if pct == "0.0%" {
			if touched {
				if funcName != "main" {
					touchedZero = append(touchedZero, fmt.Sprintf("%s:%d %s (0.0%%)", rel, lineNum, funcName))
				}
				touchedLow = append(touchedLow, fmt.Sprintf("%s:%d %s %s  [UNCOVERED]", rel, lineNum, funcName, pct))
			} else if funcName != "main" {
				untouchedZero++
			}
			continue
		}
		if touched {
			touchedLow = append(touchedLow, fmt.Sprintf("%s:%d %s %s", rel, lineNum, funcName, pct))
		} else {
			untouchedPartial++
		}
	}

	var multiStmt int
	if len(modNonTestGo) > 0 {
		if len(touchedLow) == 0 {
			fmt.Println("all diff-touched functions in modified .go files are at 100.0% coverage")
		} else {
			fmt.Printf("Touched functions <100%% coverage (%d):\n", len(touchedLow))
			for _, l := range touchedLow {
				fmt.Println("  " + l)
			}
		}
		if untouchedPartial > 0 || untouchedZero > 0 {
			fmt.Printf("Pre-existing untouched <100%% functions in modified files: %d (%d at 0.0%%)\n", untouchedPartial+untouchedZero, untouchedZero)
		}
		multiStmt = printUncoveredRanges(coverPath, modPath, modNonTestGo, untrackedSet, diffLines, touchedZero, lowNewPkgs, lowNewPkgDirs, minNewPkgCov)
	}
	if totalLine != "" {
		fmt.Println(totalLine)
	}
	return coverageStats{
		touchedZero:  len(touchedZero),
		multiStmt:    multiStmt,
		lowNewPkgs:   lowNewPkgs,
		minNewPkgCov: minNewPkgCov,
	}, true
}

func parseMinNewPkgCov() float64 {
	const defaultThreshold = 85.0
	raw := strings.TrimSpace(os.Getenv("DIFF_SUMMARY_MIN_NEW_PKG_COV"))
	if raw == "" {
		return defaultThreshold
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 || v > 100 {
		return defaultThreshold
	}
	return v
}

func findLowCoverageNewPackages(
	testOutput, modPath string,
	modNonTestGo map[string]struct{},
	minPct float64,
) ([]string, map[string]bool) {
	nonTestDirs := make(map[string]bool)
	for rel := range modNonTestGo {
		nonTestDirs[filepath.ToSlash(filepath.Dir(rel))] = true
	}
	if len(nonTestDirs) == 0 {
		return nil, nil
	}

	var low []string
	lowDirs := make(map[string]bool)
	for _, rawLine := range strings.Split(testOutput, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		status := fields[0]
		if status != "ok" && status != "?" {
			continue
		}
		imp := fields[1]
		relDir := imp
		if modPath != "" {
			if imp == modPath {
				relDir = "."
			} else if strings.HasPrefix(imp, modPath+"/") {
				relDir = strings.TrimPrefix(imp, modPath+"/")
			}
		}
		relDir = filepath.ToSlash(filepath.Clean(relDir))
		if !nonTestDirs[relDir] || !isNewPackage(relDir) {
			continue
		}
		if status == "?" && strings.Contains(line, "[no test files]") {
			low = append(low, fmt.Sprintf("%s 0.0%% (no test files)", relDir))
			lowDirs[relDir] = true
			continue
		}
		if strings.Contains(line, "[no statements]") {
			continue
		}
		idx := strings.Index(line, "coverage: ")
		if idx < 0 {
			continue
		}
		rest := strings.TrimSpace(line[idx+len("coverage: "):])
		pctTok, _, _ := strings.Cut(rest, "%")
		pct, err := strconv.ParseFloat(strings.TrimSpace(pctTok), 64)
		if err != nil {
			continue
		}
		if pct < minPct {
			low = append(low, fmt.Sprintf("%s %.1f%%", relDir, pct))
			lowDirs[relDir] = true
		}
	}
	sort.Strings(low)
	return low, lowDirs
}

func isNewPackage(relDir string) bool {
	if err := exec.Command("git", "--no-optional-locks", "rev-parse", "--verify", "HEAD").Run(); err != nil {
		return false
	}
	args := []string{"--no-optional-locks", "--literal-pathspecs", "ls-tree", "--name-only", "HEAD"}
	if relDir != "." {
		args = append(args, "--", relDir+"/")
	}
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return false
	}
	for _, raw := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		base := filepath.Base(name)
		if strings.HasSuffix(base, ".go") && !strings.HasSuffix(base, "_test.go") {
			return false
		}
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
	touchedZero []string,
	lowNewPkgs []string,
	lowNewPkgDirs map[string]bool,
	minNewPkgCov float64,
) int {
	data, err := os.ReadFile(coverPath)
	if err != nil {
		return 0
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
	var multiStmt, smallStmt []coverBlock
	for _, r := range touchedMerged {
		if r.stmts >= 3 {
			multiStmt = append(multiStmt, r)
		} else {
			smallStmt = append(smallStmt, r)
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
	sort.Slice(smallStmt, func(i, j int) bool {
		if smallStmt[i].stmts != smallStmt[j].stmts {
			return smallStmt[i].stmts > smallStmt[j].stmts
		}
		if smallStmt[i].file != smallStmt[j].file {
			return smallStmt[i].file < smallStmt[j].file
		}
		return smallStmt[i].startLine < smallStmt[j].startLine
	})
	if len(smallStmt) == 0 {
		fmt.Println("Small (1-2 stmt) uncovered DIFF-CHANGED ranges (excluding main): 0")
	} else {
		if len(lowNewPkgDirs) > 0 {
			sort.SliceStable(smallStmt, func(i, j int) bool {
				inI := lowNewPkgDirs[filepath.ToSlash(filepath.Dir(smallStmt[i].file))]
				inJ := lowNewPkgDirs[filepath.ToSlash(filepath.Dir(smallStmt[j].file))]
				return inI && !inJ
			})
		}
		smallLimit := 12
		if len(lowNewPkgDirs) > 0 {
			smallLimit = 20
		}
		fmt.Printf("Small (1-2 stmt) uncovered DIFF-CHANGED ranges (excluding main) (%d; showing up to %d):\n", len(smallStmt), smallLimit)
		printRanges(smallStmt, smallLimit, true)
	}
	if len(untouchedMerged) > 0 {
		fmt.Printf("Pre-existing untouched uncovered ranges in modified files: %d\n", len(untouchedMerged))
	}
	fmt.Println("=== Pass-2 readiness (diff-scoped coverage) ===")
	fmt.Printf("Zero-coverage functions in touched code (excluding main): %d\n", len(touchedZero))
	for _, u := range touchedZero {
		fmt.Printf("  - %s\n", u)
	}
	if len(multiStmt) == 0 {
		fmt.Println("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges (excluding main): 0")
	} else {
		fmt.Printf("Multi-statement (>=3 stmts) uncovered DIFF-CHANGED ranges (excluding main) (%d):\n", len(multiStmt))
		printRanges(multiStmt, 25, true)
	}
	if len(lowNewPkgs) > 0 {
		fmt.Printf("New packages below %.1f%% statement coverage (%d):\n", minNewPkgCov, len(lowNewPkgs))
		for _, p := range lowNewPkgs {
			fmt.Printf("  - %s\n", p)
		}
	}
	return len(multiStmt)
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

func findUncommentedDiffIgnores(files []string, untrackedSet map[string]bool, diffLines map[string]map[int]bool) []string {
	var findings []string
	for _, rel := range files {
		data, err := os.ReadFile(filepath.FromSlash(rel))
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.FromSlash(rel), data, parser.ParseComments)
		if err != nil {
			continue
		}
		commentLines := make(map[int]bool)
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				startL := fset.Position(c.Pos()).Line
				endL := fset.Position(c.End()).Line
				for l := startL; l <= endL; l++ {
					commentLines[l] = true
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) == 0 || len(assign.Rhs) == 0 {
				return true
			}
			lastLHS, ok := assign.Lhs[len(assign.Lhs)-1].(*ast.Ident)
			if !ok || lastLHS.Name != "_" {
				return true
			}
			if _, isCall := assign.Rhs[len(assign.Rhs)-1].(*ast.CallExpr); !isCall {
				return true
			}
			startL := fset.Position(assign.Pos()).Line
			endL := fset.Position(assign.End()).Line
			if !isTouchedLine(rel, startL, endL, untrackedSet, diffLines) {
				return true
			}
			hasComment := commentLines[startL-1]
			for l := startL; l <= endL && !hasComment; l++ {
				if commentLines[l] {
					hasComment = true
				}
			}
			if !hasComment {
				snip := ""
				if startL >= 1 && startL <= len(lines) {
					snip = strings.Join(strings.Fields(strings.TrimSpace(lines[startL-1])), " ")
				}
				findings = append(findings, fmt.Sprintf("%s:%d | %s", rel, startL, snip))
			}
			return true
		})
	}
	return findings
}

func findBareErrNilChecks(files []string, untrackedSet map[string]bool, diffLines map[string]map[int]bool) []string {
	var findings []string
	for _, rel := range files {
		data, err := os.ReadFile(filepath.FromSlash(rel))
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.FromSlash(rel), data, 0)
		if err != nil {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			stmt, ok := n.(*ast.IfStmt)
			if !ok || stmt.Init == nil || stmt.Else != nil || stmt.Body == nil {
				return true
			}
			assign, ok := stmt.Init.(*ast.AssignStmt)
			if !ok || assign.Tok != token.DEFINE || len(assign.Lhs) == 0 {
				return true
			}
			lastIdent, ok := assign.Lhs[len(assign.Lhs)-1].(*ast.Ident)
			if !ok || (lastIdent.Name != "err" && !strings.HasSuffix(lastIdent.Name, "Err")) {
				return true
			}
			bin, ok := stmt.Cond.(*ast.BinaryExpr)
			if !ok || bin.Op != token.EQL {
				return true
			}
			var compared string
			if id, ok := bin.X.(*ast.Ident); ok && isNilIdent(bin.Y) {
				compared = id.Name
			} else if id, ok := bin.Y.(*ast.Ident); ok && isNilIdent(bin.X) {
				compared = id.Name
			}
			if compared != lastIdent.Name || !bodyCallsTestFail(stmt.Body) {
				return true
			}
			startL := fset.Position(stmt.Pos()).Line
			endL := fset.Position(stmt.End()).Line
			if !isTouchedLine(rel, startL, endL, untrackedSet, diffLines) {
				return true
			}
			snip := ""
			if startL >= 1 && startL <= len(lines) {
				snip = strings.Join(strings.Fields(strings.TrimSpace(lines[startL-1])), " ")
				if runes := []rune(snip); len(runes) > 100 {
					snip = string(runes[:97]) + "..."
				}
			}
			findings = append(findings, fmt.Sprintf("%s:%d | %s", rel, startL, snip))
			return true
		})
	}
	return findings
}

func isNilIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "nil"
}

func bodyCallsTestFail(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Fatal", "Fatalf", "Error", "Errorf":
			found = true
			return false
		}
		return true
	})
	return found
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

type staticAPFinding struct {
	ruleID   string
	severity string
	file     string
	line     int
	msg      string
}

func findStaticAntiPatterns(modNonTest []string, untrackedSet map[string]bool, diffLines map[string]map[int]bool) []staticAPFinding {
	var out []staticAPFinding
	for _, rel := range modNonTest {
		src, err := os.ReadFile(rel)
		if err != nil {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			continue
		}
		srcLines := strings.Split(string(src), "\n")
		for _, decl := range af.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			startL := fset.Position(fd.Pos()).Line
			endL := fset.Position(fd.End()).Line
			if !isTouchedLine(rel, startL, endL, untrackedSet, diffLines) {
				continue
			}
			add := func(rule, sev string, ln int, msg string) {
				if apSuppressed(srcLines, ln, startL, rule) {
					return
				}
				out = append(out, staticAPFinding{ruleID: rule, severity: sev, file: rel, line: ln, msg: msg})
			}

			// AP-01: select { case <-ch: ... default: close(ch) }
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectStmt)
				if !ok || sel.Body == nil {
					return true
				}
				recvs := make(map[string]bool)
				var defClause *ast.CommClause
				for _, st := range sel.Body.List {
					cc, ok := st.(*ast.CommClause)
					if !ok {
						continue
					}
					if cc.Comm == nil {
						defClause = cc
						continue
					}
					if tgt := apRecvTarget(cc.Comm); tgt != "" {
						recvs[tgt] = true
					}
				}
				if defClause == nil || len(recvs) == 0 {
					return true
				}
				for _, st := range defClause.Body {
					ast.Inspect(st, func(dn ast.Node) bool {
						call, ok := dn.(*ast.CallExpr)
						if !ok || len(call.Args) != 1 {
							return true
						}
						if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "close" {
							arg := apExprStr(call.Args[0])
							if recvs[arg] {
								ln := fset.Position(call.Pos()).Line
								if isTouchedLine(rel, ln, ln, untrackedSet, diffLines) {
									add("AP-01", "blocking", ln, "TOCTOU select/default close("+arg+") race; use sync.Once or mutex")
								}
							}
						}
						return true
					})
				}
				return true
			})

			// AP-02: ASCII-only control check missing Unicode C1 (0x80..0x9f)
			if !apHasC1OrIsControl(fd.Body) {
				reported := false
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if reported {
						return false
					}
					bin, ok := n.(*ast.BinaryExpr)
					if !ok || bin.Op != token.LOR {
						return true
					}
					if apHasLowASCII(bin) && apHasDEL(bin) {
						ln := fset.Position(bin.Pos()).Line
						if isTouchedLine(rel, ln, ln, untrackedSet, diffLines) {
							add("AP-02", "advisory", ln, "ASCII-only control check misses Unicode C1 (0x80..0x9f); use unicode.IsControl/sanitize.IsControl")
							reported = true
						}
					}
					return true
				})
			}

			// AP-03: Unchecked int -> int32/int16/uint* narrowing in With*/New*
			fnName := fd.Name.Name
			if strings.HasPrefix(fnName, "With") || strings.HasPrefix(fnName, "New") {
				intParams := make(map[string]bool)
				if fd.Type.Params != nil {
					for _, fld := range fd.Type.Params.List {
						if id, ok := fld.Type.(*ast.Ident); ok && id.Name == "int" {
							for _, pn := range fld.Names {
								intParams[pn.Name] = true
							}
						}
					}
				}
				if len(intParams) > 0 {
					narrow := map[string]bool{"int32": true, "int16": true, "int8": true, "uint32": true, "uint16": true, "uint8": true}
					ast.Inspect(fd.Body, func(n ast.Node) bool {
						call, ok := n.(*ast.CallExpr)
						if !ok || len(call.Args) != 1 {
							return true
						}
						funID, ok := call.Fun.(*ast.Ident)
						if !ok || !narrow[funID.Name] {
							return true
						}
						argID, ok := call.Args[0].(*ast.Ident)
						if !ok || !intParams[argID.Name] || apHasUpperBound(fd.Body, argID.Name) {
							return true
						}
						ln := fset.Position(call.Pos()).Line
						if isTouchedLine(rel, ln, ln, untrackedSet, diffLines) {
							add("AP-03", "advisory", ln, fmt.Sprintf("unchecked int -> %s narrowing on %s in %s; validate math.Max* upper bound", funID.Name, argID.Name, fnName))
						}
						return true
					})
				}
			}

			// AP-05: Callback functional option overwrite hazard
			isCBOpt := strings.HasPrefix(fnName, "WithOn") ||
				(strings.HasPrefix(fnName, "With") && (strings.HasSuffix(fnName, "Handler") || strings.HasSuffix(fnName, "Callback") || strings.HasSuffix(fnName, "Hook")))
			if isCBOpt && fd.Type.Params != nil {
				fnParams := make(map[string]bool)
				for _, fld := range fd.Type.Params.List {
					if _, ok := fld.Type.(*ast.FuncType); ok {
						for _, pn := range fld.Names {
							fnParams[pn.Name] = true
						}
					}
				}
				if len(fnParams) > 0 {
					ast.Inspect(fd.Body, func(n ast.Node) bool {
						as, ok := n.(*ast.AssignStmt)
						if !ok || as.Tok != token.ASSIGN || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
							return true
						}
						sel, ok := as.Lhs[0].(*ast.SelectorExpr)
						if !ok {
							return true
						}
						rhsID, ok := as.Rhs[0].(*ast.Ident)
						if !ok || !fnParams[rhsID.Name] {
							return true
						}
						ref := apExprStr(sel)
						if !apFieldRead(fd.Body, ref, as) {
							ln := fset.Position(as.Pos()).Line
							if isTouchedLine(rel, ln, ln, untrackedSet, diffLines) {
								add("AP-05", "advisory", ln, fmt.Sprintf("%s overwrites %s directly instead of chaining prior callback", fnName, ref))
							}
						}
						return true
					})
				}
			}
		}
	}
	return out
}

func apSuppressed(lines []string, ln, declStart int, rule string) bool {
	check := func(i int) bool {
		if i < 1 || i > len(lines) {
			return false
		}
		idx := strings.Index(lines[i-1], "//charness:ignore")
		if idx < 0 {
			return false
		}
		rest := strings.TrimSpace(lines[i-1][idx+len("//charness:ignore"):])
		rPart, reason, ok := strings.Cut(rest, "//")
		if !ok || strings.TrimSpace(reason) == "" {
			return false
		}
		for _, tok := range strings.Fields(strings.ReplaceAll(rPart, ",", " ")) {
			if strings.EqualFold(tok, rule) {
				return true
			}
		}
		return false
	}
	return check(ln) || check(ln-1) || (declStart > 1 && check(declStart-1))
}

func apRecvTarget(comm ast.Stmt) string {
	switch s := comm.(type) {
	case *ast.ExprStmt:
		if u, ok := s.X.(*ast.UnaryExpr); ok && u.Op == token.ARROW {
			return apExprStr(u.X)
		}
	case *ast.AssignStmt:
		if len(s.Rhs) == 1 {
			if u, ok := s.Rhs[0].(*ast.UnaryExpr); ok && u.Op == token.ARROW {
				return apExprStr(u.X)
			}
		}
	}
	return ""
}

func apExprStr(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return apExprStr(x.X) + "." + x.Sel.Name
	case *ast.StarExpr:
		return "*" + apExprStr(x.X)
	default:
		return ""
	}
}

func apLitInt(e ast.Expr) (int64, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok {
		return 0, false
	}
	if lit.Kind == token.INT {
		v, err := strconv.ParseInt(strings.ReplaceAll(lit.Value, "_", ""), 0, 64)
		return v, err == nil
	}
	if lit.Kind == token.CHAR {
		u, err := strconv.Unquote(lit.Value)
		if err != nil {
			return 0, false
		}
		rs := []rune(u)
		if len(rs) == 1 {
			return int64(rs[0]), true
		}
	}
	return 0, false
}

func apHasC1OrIsControl(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "IsControl" || strings.Contains(sel.Sel.Name, "Sanitize")) {
				found = true
			}
		case *ast.BasicLit:
			if v, ok := apLitInt(x); ok && (v == 0x80 || v == 0x9f || v == 0xa0) {
				found = true
			}
		}
		return true
	})
	return found
}

func apHasLowASCII(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if bin, ok := n.(*ast.BinaryExpr); ok {
			if (bin.Op == token.LSS || bin.Op == token.LEQ) && func() bool { v, ok := apLitInt(bin.Y); return ok && (v == 0x20 || v == 0x1f) }() {
				found = true
			}
		}
		return !found
	})
	return found
}

func apHasDEL(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if bin, ok := n.(*ast.BinaryExpr); ok && bin.Op == token.EQL {
			if v, ok := apLitInt(bin.Y); ok && v == 0x7f {
				found = true
			}
			if v, ok := apLitInt(bin.X); ok && v == 0x7f {
				found = true
			}
		}
		return !found
	})
	return found
}

func apHasUpperBound(body *ast.BlockStmt, param string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		checkRHS := func(rhs ast.Expr) bool {
			if sel, ok := rhs.(*ast.SelectorExpr); ok && strings.HasPrefix(sel.Sel.Name, "Max") {
				return true
			}
			if id, ok := rhs.(*ast.Ident); ok && (strings.Contains(strings.ToLower(id.Name), "max") || strings.Contains(strings.ToLower(id.Name), "limit")) {
				return true
			}
			v, ok := apLitInt(rhs)
			return ok && v > 1
		}
		if (bin.Op == token.GTR || bin.Op == token.GEQ) && func() bool { id, ok := bin.X.(*ast.Ident); return ok && id.Name == param }() && checkRHS(bin.Y) {
			found = true
		}
		if (bin.Op == token.LSS || bin.Op == token.LEQ) && func() bool { id, ok := bin.Y.(*ast.Ident); return ok && id.Name == param }() && checkRHS(bin.X) {
			found = true
		}
		return true
	})
	return found
}

func apFieldRead(body *ast.BlockStmt, ref string, exclude *ast.AssignStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found || n == exclude {
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok && apExprStr(sel) == ref {
			found = true
			return false
		}
		return true
	})
	return found
}
