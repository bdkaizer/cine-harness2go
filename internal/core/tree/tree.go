package tree

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/procx"
)

var (
	rxDescLine       = regexp.MustCompile(`(?m)^description:\s*(.+)$`)
	rxDescNonEmpty   = regexp.MustCompile(`(?m)^description:\s*\S`)
	rxNameLine       = regexp.MustCompile(`(?m)^name:\s*(\S+)\s*$`)
	rxModeSubagent   = regexp.MustCompile(`(?m)^mode:\s*subagent\s*$`)
	rxSubagentTrue   = regexp.MustCompile(`(?m)^subagent:\s*true\s*$`)
	rxMainAgentFalse = regexp.MustCompile(`(?m)^mainAgent:\s*false\s*$`)
)

// NormalizeRel normalizes a relative path and rejects traversal escapes (`/` prefix
// or `..` path segments), iterating to a fixed point so inputs like `"./ /etc/passwd"`
// are rejected and every accepted output is unconditionally idempotent (`PathNorm.dfy`).
func NormalizeRel(rel string) (string, error) {
	r := strings.ReplaceAll(rel, "\\", "/")
	for {
		r0 := trimASCIIWs(r)
		if strings.HasPrefix(r0, "/") || slices.Contains(strings.Split(r0, "/"), "..") {
			return "", fmt.Errorf("path escapes the harness: '%s'", rel)
		}
		r1 := r0
		for strings.HasPrefix(r1, "./") {
			r1 = r1[2:]
		}
		r2 := strings.Trim(r1, "/")
		if r2 == r {
			return r2, nil
		}
		r = r2
	}
}

func trimASCIIWs(s string) string {
	return strings.Trim(s, " \t\n\r")
}

func isValidKebabName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLow := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !isLow {
			return false
		}
		if !isLow && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isValidSnakeName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLow := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isLow && c != '_' {
			return false
		}
	}
	return true
}

func isValidAssetName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func matchSkillMD(surface SurfaceSpec, rel string) string {
	pfx := surface.SkillDir + "/"
	sfx := "/SKILL.md"
	if len(rel) <= len(pfx)+len(sfx) || !strings.HasPrefix(rel, pfx) || !strings.HasSuffix(rel, sfx) {
		return ""
	}
	mid := rel[len(pfx) : len(rel)-len(sfx)]
	if isValidKebabName(mid) {
		return mid
	}
	return ""
}

func isSkillScript(surface SurfaceSpec, rel string) bool {
	return matchSkillAuxSubdir(surface, rel, "scripts")
}

func isSkillAuxFile(surface SurfaceSpec, rel string) bool {
	if isSkillScript(surface, rel) {
		return true
	}
	if !surface.AllowSkillDocSubdirs {
		return false
	}
	return matchSkillAuxSubdir(surface, rel, "references") ||
		matchSkillAuxSubdir(surface, rel, "resources") ||
		matchSkillAuxSubdir(surface, rel, "examples")
}

func matchSkillAuxSubdir(surface SurfaceSpec, rel, subdir string) bool {
	pfx := surface.SkillDir + "/"
	if !strings.HasPrefix(rel, pfx) {
		return false
	}
	rest := rel[len(pfx):]
	name, tail, hasSlash := strings.Cut(rest, "/")
	if !hasSlash || !isValidKebabName(name) {
		return false
	}
	subPfx := subdir + "/"
	if !strings.HasPrefix(tail, subPfx) {
		return false
	}
	return isValidAssetName(tail[len(subPfx):])
}

func matchSubagent(surface SurfaceSpec, rel string) string {
	dir := surface.SubagentDir
	if dir == "" {
		dir = "sub_agents"
	}
	pfx := dir + "/"
	sfx := "/AGENT.md"
	if surface.SubagentFlatMD {
		sfx = ".md"
	}
	if len(rel) <= len(pfx)+len(sfx) || !strings.HasPrefix(rel, pfx) || !strings.HasSuffix(rel, sfx) {
		return ""
	}
	mid := rel[len(pfx) : len(rel)-len(sfx)]
	if isValidKebabName(mid) {
		return mid
	}
	return ""
}

func isTopScript(rel string) bool {
	const pfx = "scripts/"
	if !strings.HasPrefix(rel, pfx) {
		return false
	}
	for _, sfx := range []string{".go", ".sh"} {
		if len(rel) > len(pfx)+len(sfx) && strings.HasSuffix(rel, sfx) {
			return isValidSnakeName(rel[len(pfx) : len(rel)-len(sfx)])
		}
	}
	return false
}

func isPluginFile(surface SurfaceSpec, rel string) bool {
	if surface.PluginDir == "" {
		return false
	}
	pfx := surface.PluginDir + "/"
	const sfx = ".ts"
	if len(rel) <= len(pfx)+len(sfx) || !strings.HasPrefix(rel, pfx) || !strings.HasSuffix(rel, sfx) {
		return false
	}
	return isValidKebabName(rel[len(pfx) : len(rel)-len(sfx)])
}

// IsAllowed reports whether rel belongs to surface's editable file whitelist.
// IsAllowed never panics or errors; escaping paths return false.
func IsAllowed(surface SurfaceSpec, rel string) bool {
	norm, err := NormalizeRel(rel)
	if err != nil {
		return false
	}
	return isAllowedNormalized(surface, norm)
}

func isAllowedNormalized(surface SurfaceSpec, norm string) bool {
	if slices.Contains(surface.AlwaysOn, norm) {
		return true
	}
	if surface.HooksFile != "" && norm == surface.HooksFile {
		return true
	}
	if matchSkillMD(surface, norm) != "" || isSkillAuxFile(surface, norm) {
		return true
	}
	if matchSubagent(surface, norm) != "" || isTopScript(norm) || isPluginFile(surface, norm) {
		return true
	}
	return false
}

// SkillNames returns the sorted unique skill names present in t.
func SkillNames(surface SurfaceSpec, t Tree) []string {
	seen := make(map[string]struct{})
	for rel := range t {
		if name := matchSkillMD(surface, rel); name != "" {
			seen[name] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// SubagentNames returns the sorted unique subagent names present in t.
func SubagentNames(surface SurfaceSpec, t Tree) []string {
	seen := make(map[string]struct{})
	for rel := range t {
		if name := matchSubagent(surface, rel); name != "" {
			seen[name] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func stubSet(surface SurfaceSpec) map[string]struct{} {
	m := make(map[string]struct{}, len(surface.Stubs))
	for _, s := range surface.Stubs {
		m[s.Path] = struct{}{}
	}
	return m
}

// ReadTree reads every allowed editable file under dir into a Tree, silently
// skipping README stubs and `__pycache__`, and returning any off-surface paths
// discovered on disk in rejected.
func ReadTree(surface SurfaceSpec, dir string) (Tree, []string, error) {
	out := make(Tree)
	rels, err := fsx.WalkFiles(dir, func(rel string) bool {
		for _, part := range strings.Split(rel, "/") {
			if part == "__pycache__" {
				return true
			}
		}
		return false
	})
	if err != nil || len(rels) == 0 {
		return out, nil, err
	}
	stubs := stubSet(surface)
	var rejected []string
	for _, rel := range rels {
		if _, isStub := stubs[rel]; isStub {
			continue
		}
		if !IsAllowed(surface, rel) {
			rejected = append(rejected, rel)
			continue
		}
		text, readErr := readFileLossyUTF8(filepath.Join(dir, filepath.FromSlash(rel)))
		if readErr != nil {
			return nil, nil, fmt.Errorf("tree: read %s: %w", rel, readErr)
		}
		out[rel] = text
	}
	return out, rejected, nil
}

func readFileLossyUTF8(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if utf8.Valid(raw) {
		return string(raw), nil
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), nil
}

// IsTree reports whether dir exists and contains at least one always-on file for surface.
func IsTree(surface SurfaceSpec, dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	for _, a := range surface.AlwaysOn {
		st, aErr := os.Stat(filepath.Join(dir, filepath.FromSlash(a)))
		if aErr == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// WriteTree materializes t into dest, deleting pre-existing editable or stub
// files while preserving off-surface files, ensuring always-on files exist, and
// optionally writing stub READMEs.
func WriteTree(surface SurfaceSpec, t Tree, dest string, writeStubs bool) error {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	normMap := make(map[string]string, len(keys))
	for _, rawRel := range keys {
		norm, nErr := NormalizeRel(rawRel)
		if nErr != nil {
			return fmt.Errorf("tree: write %q: %w", rawRel, nErr)
		}
		if !IsAllowed(surface, norm) {
			return fmt.Errorf("tree: write %q: off the editable surface", rawRel)
		}
		normMap[rawRel] = norm
	}

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fmt.Errorf("tree: mkdir %s: %w", dest, err)
	}
	stubs := stubSet(surface)
	existing, err := fsx.WalkFiles(dest, nil)
	if err != nil {
		return err
	}
	for i := len(existing) - 1; i >= 0; i-- {
		rel := existing[i]
		_, isStub := stubs[rel]
		if IsAllowed(surface, rel) || isStub {
			if rmErr := os.Remove(filepath.Join(dest, filepath.FromSlash(rel))); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				return fmt.Errorf("tree: remove %s: %w", rel, rmErr)
			}
		}
	}

	for _, a := range surface.AlwaysOn {
		p := filepath.Join(dest, filepath.FromSlash(a))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fmt.Errorf("tree: mkdir parent %s: %w", a, err)
		}
		if _, inTree := t[a]; !inTree {
			if _, stErr := os.Stat(p); errors.Is(stErr, os.ErrNotExist) {
				if wErr := os.WriteFile(p, nil, 0o644); wErr != nil {
					return fmt.Errorf("tree: init always-on %s: %w", a, wErr)
				}
			}
		}
	}

	for _, rawRel := range keys {
		norm := normMap[rawRel]
		p := filepath.Join(dest, filepath.FromSlash(norm))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fmt.Errorf("tree: mkdir parent %s: %w", norm, err)
		}
		if err := os.WriteFile(p, []byte(t[rawRel]), 0o644); err != nil {
			return fmt.Errorf("tree: write %s: %w", norm, err)
		}
	}

	if writeStubs {
		for _, stub := range surface.Stubs {
			p := filepath.Join(dest, filepath.FromSlash(stub.Path))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return fmt.Errorf("tree: mkdir stub parent %s: %w", stub.Path, err)
			}
			if _, stErr := os.Stat(p); errors.Is(stErr, os.ErrNotExist) {
				if wErr := os.WriteFile(p, []byte(stub.Body), 0o644); wErr != nil {
					return fmt.Errorf("tree: write stub %s: %w", stub.Path, wErr)
				}
			}
		}
	}
	return nil
}

// AlwaysOnText returns the surface's always-on files joined in order with `"\n\n"`.
func AlwaysOnText(surface SurfaceSpec, t Tree) string {
	parts := make([]string, len(surface.AlwaysOn))
	for i, a := range surface.AlwaysOn {
		parts[i] = t[a]
	}
	return strings.Join(parts, "\n\n")
}

// AlwaysOnSize measures the always-on body size in UTF-8 bytes (Decision D3 for
// `AGY_SURFACE`) or Unicode code points when `surface.CapInChars` is true.
func AlwaysOnSize(surface SurfaceSpec, body string) int {
	if surface.CapInChars {
		return utf8.RuneCountInString(body)
	}
	return len(body)
}

func firstChars(s string, maxChars int) string {
	if len(s) <= maxChars {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars])
}

// Autotrigger appends a trigger line into `surface.AutotriggerFile` for any
// skill in t whose name does not yet appear in AlwaysOnText, skipping repairs
// that would exceed the always-on cap. It mutates t and returns repaired names.
func Autotrigger(surface SurfaceSpec, t Tree, alwaysOnMaxOverride int) []string {
	capVal := surface.AlwaysOnMax
	if alwaysOnMaxOverride > 0 {
		capVal = alwaysOnMaxOverride
	}
	body := AlwaysOnText(surface, t)
	var fixed []string
	for _, name := range SkillNames(surface, t) {
		if strings.Contains(body, name) {
			continue
		}
		fm := firstChars(t[fmt.Sprintf("%s/%s/SKILL.md", surface.SkillDir, name)], 600)
		desc := fmt.Sprintf("the %s workflow applies", name)
		if m := rxDescLine.FindStringSubmatch(fm); len(m) == 2 {
			desc = strings.TrimRight(strings.TrimSpace(m[1]), ".")
		}
		line := strings.NewReplacer("{name}", name, "{desc}", desc).Replace(surface.TriggerLine)
		if AlwaysOnSize(surface, AlwaysOnText(surface, t))+AlwaysOnSize(surface, line)+2 > capVal {
			continue
		}
		cur := t[surface.AutotriggerFile]
		if strings.TrimSpace(cur) != "" {
			t[surface.AutotriggerFile] = strings.TrimRight(cur, " \t\r\n") + "\n" + line
		} else {
			t[surface.AutotriggerFile] = line
		}
		body = AlwaysOnText(surface, t)
		fixed = append(fixed, name)
	}
	return fixed
}

// ValidateOptions configures static harness tree validation.
type ValidateOptions struct {
	AllowSubagents  bool
	AlwaysOnMax     int // 0 uses surface.AlwaysOnMax
	ReservedScripts []string
	GoBin           string // defaults to "go"
	BashBin         string // defaults to "bash"
	SkipGoBuild     bool   // true runs go/parser syntax check only without invoking `go build`
}

// Census summarizes component counts and always-on size for a validated tree.
type Census struct {
	AlwaysOnSize int  `json:"always_on_size"`
	NFiles       int  `json:"n_files"`
	Skills       int  `json:"skills"`
	Subagents    int  `json:"sub_agents"`
	Scripts      int  `json:"scripts"`
	HasPlugins   bool `json:"-"`
	Plugins      int  `json:"plugins,omitempty"`
	HasHooks     bool `json:"-"`
	Hooks        int  `json:"hooks,omitempty"`
}

// ValidationError collects every static validation problem joined by `" | "`.
type ValidationError struct {
	Problems []string
}

// Error joins all collected validation messages with `" | "` matching tree.py:378.
func (e *ValidationError) Error() string {
	return strings.Join(e.Problems, " | ")
}

// Validate checks t against surface's static rules, collecting all errors before
// returning a *ValidationError if any rule fails.
func Validate(ctx context.Context, surface SurfaceSpec, t Tree, opts ValidateOptions) (Census, error) {
	var errs []string
	capVal := surface.AlwaysOnMax
	if opts.AlwaysOnMax > 0 {
		capVal = opts.AlwaysOnMax
	}
	reserved := opts.ReservedScripts
	if reserved == nil {
		reserved = DefaultReservedScripts
	}

	sortedKeys := make([]string, 0, len(t))
	for k := range t {
		sortedKeys = append(sortedKeys, k)
	}
	slices.Sort(sortedKeys)

	for _, rel := range sortedKeys {
		if !IsAllowed(surface, rel) {
			errs = append(errs, fmt.Sprintf("%s is off the editable surface", rel))
		}
	}

	body := AlwaysOnText(surface, t)
	bodySize := AlwaysOnSize(surface, body)
	if bodySize > capVal {
		unit := "bytes"
		if surface.CapInChars {
			unit = "chars"
		}
		errs = append(errs, fmt.Sprintf(
			"always-on content is %d %s, over the %d cap; %s",
			bodySize, unit, capVal, surface.AlwaysOnCapReason,
		))
	}
	if surface.RejectEmptyAlwaysOn && strings.TrimSpace(body) == "" && len(surface.AlwaysOn) > 0 {
		errs = append(errs, fmt.Sprintf(
			"%s is empty — it is the only always-on file on this framework, so an empty one is a harness that does not exist",
			surface.AlwaysOn[0],
		))
	}

	skills := checkSkills(surface, t, body, &errs)
	subs := checkSubagents(surface, t, opts.AllowSubagents, &errs)

	var goFiles, shFiles []string
	for _, rel := range sortedKeys {
		isGo := strings.HasSuffix(rel, ".go")
		isSh := strings.HasSuffix(rel, ".sh")
		if isTopScript(rel) || (surface.CompileSkillScripts && isSkillScript(surface, rel) && (isGo || isSh)) {
			if isGo {
				goFiles = append(goFiles, rel)
			} else if isSh {
				shFiles = append(shFiles, rel)
			}
		}
	}
	if len(goFiles) > 0 {
		goBin := opts.GoBin
		if goBin == "" {
			goBin = "go"
		}
		errs = append(errs, checkGoScripts(ctx, goBin, t, goFiles, opts.SkipGoBuild)...)
	}
	if len(shFiles) > 0 {
		bashBin := opts.BashBin
		if bashBin == "" {
			bashBin = "bash"
		}
		errs = append(errs, checkShellScripts(ctx, bashBin, t, shFiles)...)
	}

	haveScripts := collectScriptSet(surface, sortedKeys)
	if surface.HooksFile != "" {
		if hookSrc, present := t[surface.HooksFile]; present {
			errs = append(errs, CheckAgyHooks(surface.HooksFile, hookSrc, haveScripts)...)
		}
	}

	checkScriptRefs(surface, t, sortedKeys, haveScripts, reserved, &errs)

	if len(errs) > 0 {
		return Census{}, &ValidationError{Problems: errs}
	}

	nTopScripts := 0
	nPlugins := 0
	for _, rel := range sortedKeys {
		if isTopScript(rel) {
			nTopScripts++
		}
		if isPluginFile(surface, rel) {
			nPlugins++
		}
	}
	out := Census{
		AlwaysOnSize: bodySize,
		NFiles:       len(t),
		Skills:       len(skills),
		Subagents:    len(subs),
		Scripts:      nTopScripts,
	}
	if surface.PluginDir != "" {
		out.HasPlugins = true
		out.Plugins = nPlugins
	}
	if surface.HooksFile != "" {
		out.HasHooks = true
		if _, ok := t[surface.HooksFile]; ok {
			out.Hooks = 1
		}
	}
	return out, nil
}

func checkSkills(surface SurfaceSpec, t Tree, body string, errs *[]string) []string {
	skills := SkillNames(surface, t)
	for _, name := range skills {
		rel := fmt.Sprintf("%s/%s/SKILL.md", surface.SkillDir, name)
		fm := firstChars(t[rel], 600)
		if !rxDescNonEmpty.MatchString(fm) {
			*errs = append(*errs, fmt.Sprintf(
				"%s needs a `description:` in its frontmatter, or the skill is dropped SILENTLY at load",
				rel,
			))
		}
		mName := rxNameLine.FindStringSubmatch(fm)
		gotName := ""
		if len(mName) == 2 {
			gotName = mName[1]
		}
		if surface.SkillNameRule == "must_match" {
			if gotName != name {
				*errs = append(*errs, fmt.Sprintf(
					"%s needs frontmatter `name: %s` matching its directory (a mismatch is dropped SILENTLY at load)",
					rel, name,
				))
			}
		} else if gotName != "" && gotName != name {
			*errs = append(*errs, fmt.Sprintf(
				"%s frontmatter `name: %s` OVERRIDES the directory name at load, so every trigger line naming `%s` stops matching; drop the `name:` line or make it `name: %s`",
				rel, gotName, name, name,
			))
		}
		if !strings.Contains(body, name) {
			*errs = append(*errs, fmt.Sprintf(
				"skill '%s' is never named in the always-on text, so the agent will not know to invoke it — an untriggered skill is dead weight. %s",
				name, strings.ReplaceAll(surface.TriggerHint, "{name}", name),
			))
		}
	}
	return skills
}

func checkSubagents(surface SurfaceSpec, t Tree, allowSubagents bool, errs *[]string) []string {
	subs := SubagentNames(surface, t)
	if len(subs) > 0 && !allowSubagents {
		quoted := make([]string, len(subs))
		for i, s := range subs {
			quoted[i] = "'" + s + "'"
		}
		dirLabel := surface.SubagentDir
		if dirLabel == "" {
			dirLabel = "sub_agents"
		}
		*errs = append(*errs, fmt.Sprintf("%s are not available on this deployment: [%s]", dirLabel, strings.Join(quoted, ", ")))
	}
	for _, name := range subs {
		dir := surface.SubagentDir
		if dir == "" {
			dir = "sub_agents"
		}
		rel := fmt.Sprintf("%s/%s/AGENT.md", dir, name)
		if surface.SubagentFlatMD {
			rel = fmt.Sprintf("%s/%s.md", dir, name)
		}
		if slices.Contains(surface.ReservedSubagents, name) {
			*errs = append(*errs, fmt.Sprintf("%s collides with reserved built-in subagent %q", rel, name))
		}
		fm := firstChars(t[rel], 600)
		if surface.SubagentRequiresMode && !rxModeSubagent.MatchString(fm) {
			*errs = append(*errs, fmt.Sprintf("%s needs frontmatter `mode: subagent`", rel))
		}
		if !rxDescNonEmpty.MatchString(fm) {
			*errs = append(*errs, fmt.Sprintf("%s needs a `description:`", rel))
		}
		if surface.SubagentAgySchema {
			mName := rxNameLine.FindStringSubmatch(fm)
			if len(mName) != 2 || mName[1] != name {
				*errs = append(*errs, fmt.Sprintf("%s needs frontmatter `name: %s` matching its filename", rel, name))
			}
			if !rxSubagentTrue.MatchString(fm) || !rxMainAgentFalse.MatchString(fm) {
				*errs = append(*errs, fmt.Sprintf("%s needs frontmatter `subagent: true` and `mainAgent: false`", rel))
			}
			tools, ok := parseFrontmatterTools(fm)
			if !ok || len(tools) == 0 {
				*errs = append(*errs, fmt.Sprintf("%s needs an explicit `tools:` list in frontmatter", rel))
			} else {
				for _, tl := range tools {
					if !slices.Contains(AgyAllowedTools, tl) {
						*errs = append(*errs, fmt.Sprintf("%s grants unknown or disallowed agy tool %q", rel, tl))
					}
				}
			}
		}
	}
	return subs
}

func parseFrontmatterTools(fm string) ([]string, bool) {
	lines := strings.Split(fm, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, false
	}
	var tools []string
	inToolsList := false
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "---" {
			break
		}
		if strings.HasPrefix(trimmed, "tools:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "tools:"))
			if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
				inner := strings.TrimSpace(rest[1 : len(rest)-1])
				if inner == "" {
					return nil, true
				}
				for _, item := range strings.Split(inner, ",") {
					tok := strings.Trim(strings.TrimSpace(item), `"'`)
					if tok != "" {
						tools = append(tools, tok)
					}
				}
				return tools, true
			}
			inToolsList = rest == ""
			continue
		}
		if inToolsList {
			if strings.HasPrefix(trimmed, "- ") {
				tok := strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")), `"'`)
				if tok != "" {
					tools = append(tools, tok)
				}
			} else if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				inToolsList = false
			}
		}
	}
	return tools, len(tools) > 0
}

func collectScriptSet(surface SurfaceSpec, sortedKeys []string) map[string]struct{} {
	have := make(map[string]struct{})
	for _, rel := range sortedKeys {
		// Only top-level scripts/ and skill scripts/ count as executable scripts (not references/).
		if isTopScript(rel) || isSkillScript(surface, rel) {
			have[rel] = struct{}{}
		}
	}
	return have
}

func checkScriptRefs(
	surface SurfaceSpec,
	t Tree,
	sortedKeys []string,
	haveScripts map[string]struct{},
	reserved []string,
	errs *[]string,
) {
	pat := fmt.Sprintf(`(?:(?:go\s+run|bash|sh)\s+|\./)?((?:%s/[\w\-]+/)?scripts/[\w.\-]+\.(?:go|sh))`, regexp.QuoteMeta(surface.SkillDir))
	rx := regexp.MustCompile(pat)
	for _, rel := range sortedKeys {
		if matchSkillMD(surface, rel) == "" && !slices.Contains(surface.AlwaysOn, rel) {
			continue
		}
		matches := rx.FindAllStringSubmatch(t[rel], -1)
		for _, m := range matches {
			ref := m[1]
			base := ref
			if idx := strings.LastIndex(ref, "/"); idx >= 0 {
				base = ref[idx+1:]
			}
			if slices.Contains(reserved, base) {
				continue
			}
			if _, ok := haveScripts[ref]; !ok {
				*errs = append(*errs, fmt.Sprintf("%s invokes `%s` but that file is not in the harness", rel, ref))
			}
		}
	}
}

// CompileGoScript compiles a standalone single-file `package main` Go script
// into outBin using `go build` with `GOPROXY=off` (stdlib-only, deterministic).
func CompileGoScript(ctx context.Context, goBin, rel, src, outBin string) error {
	if goBin == "" {
		goBin = "go"
	}
	fset := token.NewFileSet()
	pf, parseErr := parser.ParseFile(fset, rel, src, 0)
	if parseErr != nil {
		return fmt.Errorf("%s syntax error: %v", rel, parseErr)
	}
	if pf.Name == nil || pf.Name.Name != "main" {
		gotPkg := ""
		if pf.Name != nil {
			gotPkg = pf.Name.Name
		}
		return fmt.Errorf("%s must declare `package main`, got %q", rel, gotPkg)
	}

	tmpDir, err := os.MkdirTemp("", "harness2-goscript-")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module harness2script\n\ngo 1.24\n"), 0o644); err != nil {
		return err
	}
	srcFile := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(src), 0o644); err != nil {
		return err
	}
	target := outBin
	if target == "" {
		target = filepath.Join(tmpDir, "script.bin")
	}
	env := append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0")
	res, runErr := procx.Run(ctx, procx.Spec{
		Bin:     goBin,
		Args:    []string{"build", "-o", target, srcFile},
		Dir:     tmpDir,
		Env:     env,
		Timeout: 30 * time.Second,
	})
	if runErr != nil || res.ExitCode != 0 {
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" && runErr != nil {
			detail = runErr.Error()
		}
		return fmt.Errorf("%s does not compile: %s", rel, firstChars(detail, 240))
	}
	return nil
}

func checkGoScripts(ctx context.Context, goBin string, t Tree, goFiles []string, skipBuild bool) []string {
	var errs []string
	for _, rel := range goFiles {
		src := t[rel]
		fset := token.NewFileSet()
		pf, parseErr := parser.ParseFile(fset, rel, src, 0)
		if parseErr != nil {
			errs = append(errs, fmt.Sprintf("%s does not compile: %s", rel, firstChars(parseErr.Error(), 180)))
			continue
		}
		if pf.Name == nil || pf.Name.Name != "main" {
			gotPkg := ""
			if pf.Name != nil {
				gotPkg = pf.Name.Name
			}
			errs = append(errs, fmt.Sprintf("%s must declare `package main`, got %q", rel, gotPkg))
			continue
		}
		if !skipBuild {
			if cErr := CompileGoScript(ctx, goBin, rel, src, ""); cErr != nil {
				errs = append(errs, cErr.Error())
			}
		}
	}
	return errs
}

func checkShellScripts(ctx context.Context, bashBin string, t Tree, shFiles []string) []string {
	tmpDir, err := os.MkdirTemp("", "harness2-shcheck-")
	if err != nil {
		return []string{fmt.Sprintf("shell syntax check temp dir failed: %v", err)}
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	var errs []string
	for i, rel := range shFiles {
		tmpPath := filepath.Join(tmpDir, fmt.Sprintf("s%d.sh", i))
		if wErr := os.WriteFile(tmpPath, []byte(t[rel]), 0o644); wErr != nil {
			errs = append(errs, fmt.Sprintf("%s syntax check write failed: %v", rel, wErr))
			continue
		}
		res, runErr := procx.Run(ctx, procx.Spec{
			Bin:     bashBin,
			Args:    []string{"-n", tmpPath},
			Timeout: 10 * time.Second,
		})
		if runErr != nil || res.ExitCode != 0 {
			detail := strings.TrimSpace(strings.ReplaceAll(res.Stderr, tmpPath, rel))
			if detail == "" && runErr != nil {
				detail = runErr.Error()
			}
			errs = append(errs, fmt.Sprintf("%s has a shell syntax error: %s", rel, firstChars(detail, 180)))
		}
	}
	return errs
}

// Diff summarizes file-level additions, removals, modifications, and always-on size delta.
type Diff struct {
	Added             []string `json:"added"`
	Removed           []string `json:"removed"`
	Modified          []string `json:"modified"`
	AlwaysOnSizeDelta int      `json:"always_on_char_delta"`
}

// Empty reports whether before and after have identical files and contents.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Modified) == 0
}

// DiffSummary compares before and after trees on surface.
func DiffSummary(surface SurfaceSpec, before, after Tree) Diff {
	added := make([]string, 0)
	removed := make([]string, 0)
	modified := make([]string, 0)
	for rel, afterBody := range after {
		beforeBody, existed := before[rel]
		if !existed {
			added = append(added, rel)
		} else if beforeBody != afterBody {
			modified = append(modified, rel)
		}
	}
	for rel := range before {
		if _, stillThere := after[rel]; !stillThere {
			removed = append(removed, rel)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	slices.Sort(modified)

	delta := AlwaysOnSize(surface, AlwaysOnText(surface, after)) -
		AlwaysOnSize(surface, AlwaysOnText(surface, before))
	return Diff{
		Added:             added,
		Removed:           removed,
		Modified:          modified,
		AlwaysOnSizeDelta: delta,
	}
}

// DiversityStats captures pairwise line-Jaccard similarity across candidate trees.
type DiversityStats struct {
	N               int     `json:"n"`
	NDistinct       int     `json:"n_distinct"`
	MeanLineJaccard float64 `json:"mean_line_jaccard"`
}

// Diversity computes the pairwise non-blank line Jaccard similarity over trees,
// rounded to 4 decimal places matching tree.py:diversity.
func Diversity(trees map[string]Tree) DiversityStats {
	names := make([]string, 0, len(trees))
	for k := range trees {
		names = append(names, k)
	}
	slices.Sort(names)
	n := len(names)
	if n < 2 {
		return DiversityStats{N: n, NDistinct: n, MeanLineJaccard: 1.0}
	}

	lineSets := make(map[string]map[string]struct{}, n)
	distinctSigs := make(map[string]struct{}, n)
	for _, name := range names {
		t := trees[name]
		ls := make(map[string]struct{})
		rels := make([]string, 0, len(t))
		for rel := range t {
			rels = append(rels, rel)
		}
		slices.Sort(rels)

		var sigBuilder strings.Builder
		for _, rel := range rels {
			content := t[rel]
			sigBuilder.WriteString(rel)
			sigBuilder.WriteByte(0)
			sigBuilder.WriteString(content)
			sigBuilder.WriteByte(0)
			for _, ln := range splitLinesPython(content) {
				if strings.TrimSpace(ln) != "" {
					ls[rel+":"+ln] = struct{}{}
				}
			}
		}
		lineSets[name] = ls
		distinctSigs[sigBuilder.String()] = struct{}{}
	}

	var simSum float64
	pairs := 0
	for i := 0; i < n; i++ {
		setA := lineSets[names[i]]
		for j := i + 1; j < n; j++ {
			setB := lineSets[names[j]]
			inter := 0
			for item := range setA {
				if _, ok := setB[item]; ok {
					inter++
				}
			}
			union := len(setA) + len(setB) - inter
			if union == 0 {
				simSum += 1.0
			} else {
				simSum += float64(inter) / float64(union)
			}
			pairs++
		}
	}
	mean := math.Round((simSum/float64(pairs))*1e4) / 1e4
	return DiversityStats{
		N:               n,
		NDistinct:       len(distinctSigs),
		MeanLineJaccard: mean,
	}
}

func splitLinesPython(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
