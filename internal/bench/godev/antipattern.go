package godev

import (
	"bufio"
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// StaticAuditMode controls how Layer 2 AST anti-pattern hits affect verification.
const (
	StaticAuditModeAdvisory = "advisory"
	StaticAuditModeBlocking = "blocking"
)

// StaticFinding records one deterministic Go AST anti-pattern match in diff-touched code.
type StaticFinding struct {
	RuleID       string `json:"rule_id"`
	Severity     string `json:"severity"` // "blocking" | "advisory"
	File         string `json:"file"`
	Line         int    `json:"line"`
	Title        string `json:"title"`
	Detail       string `json:"detail"`
	SuggestedFix string `json:"suggested_fix"`
}

// StaticAuditReport summarizes Layer 2 static anti-pattern scanning over a candidate patch.
type StaticAuditReport struct {
	Mode          string          `json:"mode"`
	FilesScanned  int             `json:"files_scanned"`
	BlockingCount int             `json:"blocking_count"`
	AdvisoryCount int             `json:"advisory_count"`
	Findings      []StaticFinding `json:"findings,omitempty"`
}

// AnalyzeStaticAntiPatterns parses diff-touched non-test `.go` files inside workDir
// using Go's stdlib `go/parser` and `go/ast`, flagging proven greenfield escape classes
// (`AP-01`..`AP-05`). Inline suppressions of the form `//charness:ignore AP-03 // reason`
// skip the named rule on that line or enclosing declaration.
func AnalyzeStaticAntiPatterns(workDir string, patchBytes []byte, mode string) (StaticAuditReport, error) {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	if normMode == "" {
		normMode = StaticAuditModeAdvisory
	}
	rep := StaticAuditReport{Mode: normMode}
	touchedLines := parsePatchAddedLines(patchBytes)
	if len(touchedLines) == 0 {
		return rep, nil
	}

	files := make([]string, 0, len(touchedLines))
	for rel := range touchedLines {
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		files = append(files, rel)
	}
	slices.Sort(files)

	// Pre-index package struct definitions so AP-04 can see struct fields across files in the same dir.
	pkgStructsCache := make(map[string]map[string]structFieldInfo)

	for _, rel := range files {
		absPath := filepath.Join(workDir, filepath.FromSlash(rel))
		src, err := os.ReadFile(absPath)
		if err != nil {
			continue
		}
		if hasGoBuildIgnore(src) {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, absPath, src, parser.ParseComments)
		if err != nil {
			continue
		}
		rep.FilesScanned++
		lines := touchedLines[rel]
		srcLines := strings.Split(string(src), "\n")
		pkgDir := filepath.Dir(absPath)
		pkgStructs, ok := pkgStructsCache[pkgDir]
		if !ok {
			pkgStructs = collectPackageStructInfo(pkgDir)
			pkgStructsCache[pkgDir] = pkgStructs
		}

		fileFindings := inspectFileAntiPatterns(fset, af, rel, srcLines, lines, pkgStructs)
		rep.Findings = append(rep.Findings, fileFindings...)
	}

	slices.SortFunc(rep.Findings, func(a, b StaticFinding) int {
		if c := cmp.Compare(a.File, b.File); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Line, b.Line); c != 0 {
			return c
		}
		return cmp.Compare(a.RuleID, b.RuleID)
	})
	for _, f := range rep.Findings {
		if f.Severity == "blocking" {
			rep.BlockingCount++
		} else {
			rep.AdvisoryCount++
		}
	}
	return rep, nil
}

type structFieldInfo struct {
	pointerLikeFields []string
}

func collectPackageStructInfo(dir string) map[string]structFieldInfo {
	out := make(map[string]structFieldInfo)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(dir, name))
		if rErr != nil || hasGoBuildIgnore(raw) {
			continue
		}
		fset := token.NewFileSet()
		af, pErr := parser.ParseFile(fset, name, raw, 0)
		if pErr != nil {
			continue
		}
		for _, decl := range af.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				var ptrFields []string
				for _, fld := range st.Fields.List {
					if isPointerLikeExpr(fld.Type) {
						if len(fld.Names) == 0 {
							ptrFields = append(ptrFields, exprString(fld.Type))
						} else {
							for _, id := range fld.Names {
								ptrFields = append(ptrFields, id.Name)
							}
						}
					}
				}
				if len(ptrFields) > 0 {
					out[ts.Name.Name] = structFieldInfo{pointerLikeFields: ptrFields}
				}
			}
		}
	}
	return out
}

func isPointerLikeExpr(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.StarExpr, *ast.ArrayType, *ast.MapType:
		if arr, ok := t.(*ast.ArrayType); ok && arr.Len != nil {
			// Fixed-size array is value-copied, unless element type is pointer-like.
			return isPointerLikeExpr(arr.Elt)
		}
		return true
	default:
		return false
	}
}

func inspectFileAntiPatterns(
	fset *token.FileSet,
	af *ast.File,
	rel string,
	srcLines []string,
	touched map[int]bool,
	pkgStructs map[string]structFieldInfo,
) []StaticFinding {
	var findings []StaticFinding
	addFinding := func(f StaticFinding, declStartLine int) {
		if isSuppressed(srcLines, f.Line, declStartLine, f.RuleID) {
			return
		}
		findings = append(findings, f)
	}

	for _, decl := range af.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		startLine := fset.Position(fd.Pos()).Line
		endLine := fset.Position(fd.End()).Line
		if !anyLineTouched(touched, startLine, endLine) {
			continue
		}

		// AP-01: select { case <-ch: ... default: close(ch) }
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectStmt)
			if !ok || sel.Body == nil {
				return true
			}
			recvTargets := make(map[string]bool)
			var defaultClause *ast.CommClause
			for _, stmt := range sel.Body.List {
				cc, ok := stmt.(*ast.CommClause)
				if !ok {
					continue
				}
				if cc.Comm == nil {
					defaultClause = cc
					continue
				}
				if target := extractChannelRecvTarget(cc.Comm); target != "" {
					recvTargets[target] = true
				}
			}
			if defaultClause == nil || len(recvTargets) == 0 {
				return true
			}
			for _, st := range defaultClause.Body {
				ast.Inspect(st, func(dn ast.Node) bool {
					call, ok := dn.(*ast.CallExpr)
					if !ok || len(call.Args) != 1 {
						return true
					}
					id, ok := call.Fun.(*ast.Ident)
					if !ok || id.Name != "close" {
						return true
					}
					closedExpr := exprString(call.Args[0])
					if recvTargets[closedExpr] {
						ln := fset.Position(call.Pos()).Line
						if touched[ln] || anyLineTouched(touched, fset.Position(sel.Pos()).Line, fset.Position(sel.End()).Line) {
							addFinding(StaticFinding{
								RuleID:       "AP-01",
								Severity:     "blocking",
								File:         rel,
								Line:         ln,
								Title:        "TOCTOU select/default close(ch) race",
								Detail:       fmt.Sprintf("select receives from %s and calls close(%s) in default branch; concurrent callers can double-close and panic", closedExpr, closedExpr),
								SuggestedFix: "Guard channel closing with sync.Once or hold an exclusive mutex across close.",
							}, startLine)
						}
					}
					return true
				})
			}
			return true
		})

		// AP-02: ASCII-only control check missing Unicode C1 (0x80..0x9F)
		checkAP02(fset, fd, rel, touched, startLine, addFinding)

		// AP-03: Unchecked int -> int32/int16/uint* narrowing in With* / New* functions
		checkAP03(fset, fd, rel, touched, startLine, addFinding)

		// AP-04: Shallow clone of struct with pointer/slice/map subfields
		checkAP04(fset, fd, rel, touched, startLine, pkgStructs, addFinding)

		// AP-05: Functional option callback overwrite hazard in WithOn* / With*Handler / With*Callback
		checkAP05(fset, fd, rel, touched, startLine, addFinding)
	}
	return findings
}

func checkAP02(
	fset *token.FileSet,
	fd *ast.FuncDecl,
	rel string,
	touched map[int]bool,
	declStart int,
	add func(StaticFinding, int),
) {
	if funcHandlesUnicodeC1OrIsControl(fd.Body) {
		return
	}
	reported := false
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if reported {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok || bin.Op != token.LOR {
			return true
		}
		if hasLowASCIIControlCmp(bin) && hasDELCmp(bin) {
			ln := fset.Position(bin.Pos()).Line
			if touched[ln] || anyLineTouched(touched, fset.Position(bin.Pos()).Line, fset.Position(bin.End()).Line) {
				add(StaticFinding{
					RuleID:       "AP-02",
					Severity:     "advisory",
					File:         rel,
					Line:         ln,
					Title:        "ASCII-only control check misses Unicode C1 controls (U+0080..U+009F)",
					Detail:       fmt.Sprintf("function %s checks ASCII C0 (<0x20) and DEL (0x7f) without checking Unicode C1 controls (0x80..0x9f) or calling unicode.IsControl/sanitize.IsControl", fd.Name.Name),
					SuggestedFix: "Use unicode.IsControl(r) (or repo sanitize.IsControl(r)) or also reject 0x80 <= r && r <= 0x9f.",
				}, declStart)
				reported = true
				return false
			}
		}
		return true
	})
}

func funcHandlesUnicodeC1OrIsControl(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		switch x := n.(type) {
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "IsControl" || strings.Contains(sel.Sel.Name, "Sanitize") {
					found = true
					return false
				}
			}
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "isControl" {
				found = true
				return false
			}
		case *ast.BasicLit:
			if v, ok := parseIntOrCharLit(x); ok && (v == 0x80 || v == 0x9f || v == 0xa0) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func hasLowASCIIControlCmp(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		switch bin.Op {
		case token.LSS, token.LEQ:
			if v, ok := parseIntOrCharLit(bin.Y); ok && (v == 0x20 || v == 0x1f) {
				found = true
			}
		case token.GTR, token.GEQ:
			if v, ok := parseIntOrCharLit(bin.X); ok && (v == 0x20 || v == 0x1f) {
				found = true
			}
		}
		return true
	})
	return found
}

func hasDELCmp(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok || bin.Op != token.EQL {
			return true
		}
		if v, ok := parseIntOrCharLit(bin.Y); ok && v == 0x7f {
			found = true
		}
		if v, ok := parseIntOrCharLit(bin.X); ok && v == 0x7f {
			found = true
		}
		return true
	})
	return found
}

func checkAP03(
	fset *token.FileSet,
	fd *ast.FuncDecl,
	rel string,
	touched map[int]bool,
	declStart int,
	add func(StaticFinding, int),
) {
	name := fd.Name.Name
	if !strings.HasPrefix(name, "With") && !strings.HasPrefix(name, "New") {
		return
	}
	intParams := make(map[string]bool)
	if fd.Type.Params != nil {
		for _, field := range fd.Type.Params.List {
			if id, ok := field.Type.(*ast.Ident); ok && id.Name == "int" {
				for _, pn := range field.Names {
					intParams[pn.Name] = true
				}
			}
		}
	}
	if len(intParams) == 0 {
		return
	}
	narrowTargets := map[string]bool{
		"int32":  true,
		"int16":  true,
		"int8":   true,
		"uint32": true,
		"uint16": true,
		"uint8":  true,
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		funID, ok := call.Fun.(*ast.Ident)
		if !ok || !narrowTargets[funID.Name] {
			return true
		}
		argID, ok := call.Args[0].(*ast.Ident)
		if !ok || !intParams[argID.Name] {
			return true
		}
		if hasUpperBoundCheckForParam(fd.Body, argID.Name) {
			return true
		}
		ln := fset.Position(call.Pos()).Line
		if touched[ln] {
			add(StaticFinding{
				RuleID:       "AP-03",
				Severity:     "advisory",
				File:         rel,
				Line:         ln,
				Title:        fmt.Sprintf("Unchecked int -> %s narrowing on parameter %q", funID.Name, argID.Name),
				Detail:       fmt.Sprintf("%s converts int parameter %q to %s without an upper-bound guard (e.g. math.MaxInt32/math.MaxUint*)", name, argID.Name, funID.Name),
				SuggestedFix: fmt.Sprintf("Validate upper bound before narrowing %s to %s (and add a 64-bit overflow boundary test).", argID.Name, funID.Name),
			}, declStart)
		}
		return true
	})
}

func hasUpperBoundCheckForParam(body *ast.BlockStmt, param string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		// Match `param > X`, `param >= X`, `X < param`, `X <= param` where X is not 0 or 1.
		switch bin.Op {
		case token.GTR, token.GEQ:
			if id, ok := bin.X.(*ast.Ident); ok && id.Name == param {
				if isUpperBoundRHS(bin.Y) {
					found = true
				}
			}
		case token.LSS, token.LEQ:
			if id, ok := bin.Y.(*ast.Ident); ok && id.Name == param {
				if isUpperBoundRHS(bin.X) {
					found = true
				}
			}
		}
		return true
	})
	return found
}

func isUpperBoundRHS(e ast.Expr) bool {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if strings.HasPrefix(sel.Sel.Name, "Max") {
			return true
		}
	}
	if id, ok := e.(*ast.Ident); ok {
		low := strings.ToLower(id.Name)
		if strings.Contains(low, "max") || strings.Contains(low, "limit") {
			return true
		}
	}
	if v, ok := parseIntOrCharLit(e); ok && v > 1 {
		return true
	}
	return false
}

func checkAP04(
	fset *token.FileSet,
	fd *ast.FuncDecl,
	rel string,
	touched map[int]bool,
	declStart int,
	pkgStructs map[string]structFieldInfo,
	add func(StaticFinding, int),
) {
	lowName := strings.ToLower(fd.Name.Name)
	if !strings.HasPrefix(lowName, "clone") && !strings.HasPrefix(lowName, "copy") {
		return
	}
	if fd.Type.Params == nil || len(fd.Type.Params.List) == 0 {
		return
	}
	// Map parameter names to local struct type names (for `*MyStruct` or `MyStruct`).
	paramStruct := make(map[string]string)
	for _, field := range fd.Type.Params.List {
		tName := baseStructTypeName(field.Type)
		if tName == "" {
			continue
		}
		for _, pn := range field.Names {
			paramStruct[pn.Name] = tName
		}
	}
	if len(paramStruct) == 0 {
		return
	}

	// Find `cp := *src` shallow dereference assignments.
	for _, stmt := range fd.Body.List {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			continue
		}
		lhsID, ok := assign.Lhs[0].(*ast.Ident)
		if !ok {
			continue
		}
		star, ok := assign.Rhs[0].(*ast.StarExpr)
		if !ok {
			continue
		}
		srcID, ok := star.X.(*ast.Ident)
		if !ok {
			continue
		}
		tName, ok := paramStruct[srcID.Name]
		if !ok {
			continue
		}
		info, hasLocalStruct := pkgStructs[tName]
		if !hasLocalStruct || len(info.pointerLikeFields) == 0 {
			continue
		}
		assignedFields := collectAssignedStructFields(fd.Body, lhsID.Name)
		var missing []string
		for _, pf := range info.pointerLikeFields {
			if !assignedFields[pf] {
				missing = append(missing, pf)
			}
		}
		if len(missing) > 0 {
			ln := fset.Position(assign.Pos()).Line
			if touched[ln] {
				add(StaticFinding{
					RuleID:       "AP-04",
					Severity:     "advisory",
					File:         rel,
					Line:         ln,
					Title:        fmt.Sprintf("Shallow struct clone of %s leaves pointer/slice/map field(s) aliased", tName),
					Detail:       fmt.Sprintf("%s performs shallow copy `%s := *%s` without deep-cloning field(s): %s", fd.Name.Name, lhsID.Name, srcID.Name, strings.Join(missing, ", ")),
					SuggestedFix: "Deep-clone every pointer, slice, and map subfield and add a bidirectional mutation-isolation test.",
				}, declStart)
			}
		}
	}
}

func baseStructTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return baseStructTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func collectAssignedStructFields(body *ast.BlockStmt, varName string) map[string]bool {
	out := make(map[string]bool)
	ast.Inspect(body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range assign.Lhs {
			sel, ok := lhs.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == varName {
				out[sel.Sel.Name] = true
			}
		}
		return true
	})
	return out
}

func checkAP05(
	fset *token.FileSet,
	fd *ast.FuncDecl,
	rel string,
	touched map[int]bool,
	declStart int,
	add func(StaticFinding, int),
) {
	name := fd.Name.Name
	isCallbackOpt := strings.HasPrefix(name, "WithOn") ||
		(strings.HasPrefix(name, "With") && (strings.HasSuffix(name, "Handler") || strings.HasSuffix(name, "Callback") || strings.HasSuffix(name, "Hook")))
	if !isCallbackOpt || fd.Type.Params == nil {
		return
	}
	funcParams := make(map[string]bool)
	for _, field := range fd.Type.Params.List {
		if _, ok := field.Type.(*ast.FuncType); ok {
			for _, pn := range field.Names {
				funcParams[pn.Name] = true
			}
		}
	}
	if len(funcParams) == 0 {
		return
	}

	// Look for direct `cfg.field = fn` where `cfg.field` is never read/chained prior to overwrite.
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			return true
		}
		sel, ok := assign.Lhs[0].(*ast.SelectorExpr)
		if !ok {
			return true
		}
		rhsID, ok := assign.Rhs[0].(*ast.Ident)
		if !ok || !funcParams[rhsID.Name] {
			return true
		}
		fieldRef := exprString(sel)
		if fieldIsReadInBlock(fd.Body, fieldRef, assign) {
			return true
		}
		ln := fset.Position(assign.Pos()).Line
		if touched[ln] {
			add(StaticFinding{
				RuleID:       "AP-05",
				Severity:     "advisory",
				File:         rel,
				Line:         ln,
				Title:        fmt.Sprintf("Functional option %s overwrites existing callback %s", name, fieldRef),
				Detail:       fmt.Sprintf("%s assigns `%s = %s` directly without chaining against an existing non-nil callback; wrapper controllers appending internal hooks will silently drop caller callbacks", name, fieldRef, rhsID.Name),
				SuggestedFix: "Capture `prev := " + fieldRef + "` and chain non-nil callbacks in registration order (prev first, then new callback).",
			}, declStart)
		}
		return true
	})
}

func fieldIsReadInBlock(body *ast.BlockStmt, fieldRef string, excludeAssign *ast.AssignStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		if n == excludeAssign {
			// Skip only the LHS of excludeAssign; still inspect RHS if needed.
			for _, rhs := range excludeAssign.Rhs {
				if exprContainsSelector(rhs, fieldRef) {
					found = true
				}
			}
			return false
		}
		if sel, ok := n.(*ast.SelectorExpr); ok && exprString(sel) == fieldRef {
			found = true
			return false
		}
		return true
	})
	return found
}

func exprContainsSelector(e ast.Expr, target string) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && exprString(sel) == target {
			found = true
			return false
		}
		return true
	})
	return found
}

func extractChannelRecvTarget(comm ast.Stmt) string {
	switch s := comm.(type) {
	case *ast.ExprStmt:
		if u, ok := s.X.(*ast.UnaryExpr); ok && u.Op == token.ARROW {
			return exprString(u.X)
		}
	case *ast.AssignStmt:
		if len(s.Rhs) == 1 {
			if u, ok := s.Rhs[0].(*ast.UnaryExpr); ok && u.Op == token.ARROW {
				return exprString(u.X)
			}
		}
	}
	return ""
}

func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprString(x.X) + "." + x.Sel.Name
	case *ast.StarExpr:
		return "*" + exprString(x.X)
	case *ast.IndexExpr:
		return exprString(x.X) + "[" + exprString(x.Index) + "]"
	default:
		return ""
	}
}

func parseIntOrCharLit(e ast.Expr) (int64, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok {
		return 0, false
	}
	switch lit.Kind {
	case token.INT:
		v, err := strconv.ParseInt(strings.ReplaceAll(lit.Value, "_", ""), 0, 64)
		return v, err == nil
	case token.CHAR:
		u, err := strconv.Unquote(lit.Value)
		if err != nil {
			return 0, false
		}
		runes := []rune(u)
		if len(runes) != 1 {
			return 0, false
		}
		return int64(runes[0]), true
	default:
		return 0, false
	}
}

func hasGoBuildIgnore(src []byte) bool {
	sc := bufio.NewScanner(strings.NewReader(string(src)))
	for i := 0; i < 12 && sc.Scan(); i++ {
		ln := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(ln, "package ") {
			return false
		}
		if ln == "//go:build ignore" || ln == "// +build ignore" {
			return true
		}
	}
	return false
}

func isSuppressed(srcLines []string, line, declStart int, ruleID string) bool {
	checkLine := func(ln int) bool {
		if ln < 1 || ln > len(srcLines) {
			return false
		}
		text := srcLines[ln-1]
		idx := strings.Index(text, "//charness:ignore")
		if idx < 0 {
			return false
		}
		rest := strings.TrimSpace(text[idx+len("//charness:ignore"):])
		// Require a reason comment (`// ...`) after rule ID.
		rulePart, reasonPart, hasReason := strings.Cut(rest, "//")
		if !hasReason || strings.TrimSpace(reasonPart) == "" {
			return false
		}
		for _, tok := range strings.Fields(strings.ReplaceAll(rulePart, ",", " ")) {
			if strings.EqualFold(tok, ruleID) {
				return true
			}
		}
		return false
	}
	if checkLine(line) || checkLine(line-1) {
		return true
	}
	if declStart > 1 && checkLine(declStart-1) {
		return true
	}
	return false
}

func anyLineTouched(touched map[int]bool, start, end int) bool {
	for ln := start; ln <= end; ln++ {
		if touched[ln] {
			return true
		}
	}
	return false
}

// parsePatchAddedLines extracts 1-based new-file line numbers added/modified per file in patchBytes.
func parsePatchAddedLines(patchBytes []byte) map[string]map[int]bool {
	out := make(map[string]map[int]bool)
	sc := bufio.NewScanner(strings.NewReader(string(patchBytes)))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	curFile := ""
	curLine := 0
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
			if out[curFile] == nil {
				out[curFile] = make(map[int]bool)
			}
			continue
		}
		if curFile == "" {
			continue
		}
		if strings.HasPrefix(ln, "@@ ") {
			// Format: @@ -a,b +c,d @@
			if plusIdx := strings.Index(ln, "+"); plusIdx >= 0 {
				rest := ln[plusIdx+1:]
				numStr := rest
				if sp := strings.IndexAny(rest, ", "); sp >= 0 {
					numStr = rest[:sp]
				}
				if n, err := strconv.Atoi(numStr); err == nil {
					curLine = n
				}
			}
			continue
		}
		if strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++") {
			if curLine > 0 {
				out[curFile][curLine] = true
				curLine++
			}
		} else if strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---") {
			// Deleted line does not advance new-file line number.
		} else if strings.HasPrefix(ln, " ") || ln == "" {
			if curLine > 0 {
				curLine++
			}
		}
	}
	return out
}
