package tree

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// OrderedJSONVal is an order-preserving JSON AST used for duplicate-key-aware
// validation of `hooks.json` (matching spec/dafny/Hooks.dfy).
type OrderedJSONVal struct {
	Kind   string // "null", "bool", "int", "float", "str", "arr", "obj"
	Bool   bool
	Int    int64
	Str    string
	Items  []OrderedJSONVal
	Fields []OrderedJSONField
}

// OrderedJSONField represents one key-value pair in a JSON object in source order.
type OrderedJSONField struct {
	Key string
	Val OrderedJSONVal
}

// ParseOrderedJSON parses raw JSON into an OrderedJSONVal while preserving
// duplicate object keys so schema validators can reject ambiguous definitions.
func ParseOrderedJSON(src string) (OrderedJSONVal, error) {
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	val, err := parseNextJSONValue(dec)
	if err != nil {
		return OrderedJSONVal{}, err
	}
	if _, extraErr := dec.Token(); extraErr != io.EOF {
		return OrderedJSONVal{}, fmt.Errorf("trailing data after top-level JSON value")
	}
	return val, nil
}

func parseNextJSONValue(dec *json.Decoder) (OrderedJSONVal, error) {
	tok, err := dec.Token()
	if err != nil {
		return OrderedJSONVal{}, err
	}
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			var fields []OrderedJSONField
			for dec.More() {
				kTok, kErr := dec.Token()
				if kErr != nil {
					return OrderedJSONVal{}, kErr
				}
				key, ok := kTok.(string)
				if !ok {
					return OrderedJSONVal{}, fmt.Errorf("expected object key string")
				}
				fVal, vErr := parseNextJSONValue(dec)
				if vErr != nil {
					return OrderedJSONVal{}, vErr
				}
				fields = append(fields, OrderedJSONField{Key: key, Val: fVal})
			}
			if _, endErr := dec.Token(); endErr != nil {
				return OrderedJSONVal{}, endErr
			}
			return OrderedJSONVal{Kind: "obj", Fields: fields}, nil

		case '[':
			var items []OrderedJSONVal
			for dec.More() {
				elem, eErr := parseNextJSONValue(dec)
				if eErr != nil {
					return OrderedJSONVal{}, eErr
				}
				items = append(items, elem)
			}
			if _, endErr := dec.Token(); endErr != nil {
				return OrderedJSONVal{}, endErr
			}
			return OrderedJSONVal{Kind: "arr", Items: items}, nil

		default:
			return OrderedJSONVal{}, fmt.Errorf("unexpected delimiter %q", v)
		}
	case nil:
		return OrderedJSONVal{Kind: "null"}, nil
	case bool:
		return OrderedJSONVal{Kind: "bool", Bool: v}, nil
	case string:
		return OrderedJSONVal{Kind: "str", Str: v}, nil
	case json.Number:
		if n, iErr := v.Int64(); iErr == nil && !strings.ContainsAny(v.String(), ".eE") {
			return OrderedJSONVal{Kind: "int", Int: n}, nil
		}
		return OrderedJSONVal{Kind: "float"}, nil
	default:
		return OrderedJSONVal{}, fmt.Errorf("unsupported JSON token %T", tok)
	}
}

// ValidateAgyHooksAST validates a parsed OrderedJSONVal against the Antigravity
// `hooks.json` schema (§2.3), matching `HooksSpec.ValidateAgyHooks` in Dafny.
func ValidateAgyHooksAST(doc OrderedJSONVal, treeScripts map[string]struct{}) []string {
	if doc.Kind != "obj" || len(doc.Fields) == 0 {
		return []string{"hooks.json must be a non-empty JSON object of named hooks"}
	}
	if hasDuplicateKeys(doc.Fields) {
		return []string{"hooks.json contains duplicate top-level hook names"}
	}
	var errs []string
	for _, entry := range doc.Fields {
		hname := entry.Key
		spec := entry.Val
		if !isValidKebabName(hname) {
			errs = append(errs, "invalid hook name: "+hname)
		} else if strings.HasPrefix(hname, "harness2-") {
			errs = append(errs, "hook name uses reserved harness2- prefix: "+hname)
		}
		if spec.Kind != "obj" {
			errs = append(errs, "hook spec must be a JSON object: "+hname)
			continue
		}
		if hasDuplicateKeys(spec.Fields) {
			errs = append(errs, "duplicate event key in hook: "+hname)
			continue
		}
		for _, evField := range spec.Fields {
			ev := evField.Key
			val := evField.Val
			switch ev {
			case "enabled":
				if val.Kind != "bool" {
					errs = append(errs, "enabled must be boolean")
				}
			case "PreToolUse", "PostToolUse":
				if val.Kind != "arr" {
					errs = append(errs, ev+" must map to a list of matcher groups")
					continue
				}
				for _, grp := range val.Items {
					errs = append(errs, checkAgyMatcherGroup(grp, treeScripts)...)
				}
			case "SessionStart", "PreInvocation", "PostInvocation", "Stop":
				if val.Kind != "arr" {
					errs = append(errs, ev+" must map to a flat list of handlers")
					continue
				}
				for _, h := range val.Items {
					errs = append(errs, checkAgyHandler(h, treeScripts)...)
				}
			default:
				errs = append(errs, "unknown hook event: "+ev)
			}
		}
	}
	return errs
}

func checkAgyMatcherGroup(grp OrderedJSONVal, treeScripts map[string]struct{}) []string {
	if grp.Kind != "obj" {
		return []string{"tool hook entry must be a matcher group object"}
	}
	if hasDuplicateKeys(grp.Fields) {
		return []string{"duplicate key in matcher group"}
	}
	for _, f := range grp.Fields {
		if f.Key != "matcher" && f.Key != "hooks" {
			return []string{"unknown key in matcher group"}
		}
	}
	var errs []string
	if mf, ok := findField(grp.Fields, "matcher"); ok {
		if mf.Kind != "str" || !isValidAgyMatcher(mf.Str) {
			errs = append(errs, "invalid RE2 matcher regex")
		}
	}
	hf, hasHooks := findField(grp.Fields, "hooks")
	if !hasHooks || hf.Kind != "arr" || len(hf.Items) == 0 {
		errs = append(errs, "matcher group requires non-empty hooks array")
	} else {
		for _, h := range hf.Items {
			errs = append(errs, checkAgyHandler(h, treeScripts)...)
		}
	}
	return errs
}

func isValidAgyMatcher(m string) bool {
	if m == "*" || m == "" {
		return true
	}
	_, err := regexp.Compile(m)
	return err == nil
}

func checkAgyHandler(h OrderedJSONVal, treeScripts map[string]struct{}) []string {
	if h.Kind != "obj" {
		return []string{"hook handler must be a JSON object"}
	}
	if hasDuplicateKeys(h.Fields) {
		return []string{"duplicate key in hook handler"}
	}
	for _, f := range h.Fields {
		if f.Key != "type" && f.Key != "command" && f.Key != "timeout" {
			return []string{"unknown key in hook handler"}
		}
	}
	var errs []string
	if tf, ok := findField(h.Fields, "type"); ok {
		if tf.Kind != "str" || tf.Str != "command" {
			errs = append(errs, "hook handler type must be command")
		}
	}
	cf, hasCmd := findField(h.Fields, "command")
	if !hasCmd || cf.Kind != "str" || trimASCIIWs(cf.Str) == "" {
		errs = append(errs, "hook handler requires non-blank command")
	} else if hasShellMeta(cf.Str) {
		errs = append(errs, "hook command must not contain shell metacharacters")
	} else {
		target := ExtractAgyHookScriptTarget(cf.Str)
		if target == "" {
			errs = append(errs, "hook command must invoke a tree-local Go or shell script")
		} else if _, exists := treeScripts[target]; !exists {
			errs = append(errs, "hook command references missing tree script")
		}
	}
	if tmf, ok := findField(h.Fields, "timeout"); ok {
		if tmf.Kind != "int" || tmf.Int < 1 || tmf.Int > 600 {
			errs = append(errs, "hook timeout must be integer seconds in [1, 600]")
		}
	}
	return errs
}

func hasShellMeta(s string) bool {
	return strings.ContainsAny(s, ";|&`$()<>\n\r")
}

func firstNonWsToken(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}

// ExtractAgyHookScriptTarget extracts the tree-relative script path referenced
// by an Antigravity hook command invoking a tree-local Go or shell script
// (`go run ../scripts/<x>.go`, `bash|sh ../scripts/<x>.sh`, `../scripts/<x>.sh`,
// or the `skills/<n>/scripts/` equivalents), rejecting shell metacharacters and
// stripping trailing CLI arguments (`HooksSpec.dfy`).
func ExtractAgyHookScriptTarget(cmd string) string {
	if hasShellMeta(cmd) {
		return ""
	}
	prefixes := []struct {
		rawPfx  string
		treePfx string
		ext     string
	}{
		{"go run ../scripts/", "scripts/", ".go"},
		{"go run skills/", "skills/", ".go"},
		{"bash ../scripts/", "scripts/", ".sh"},
		{"sh ../scripts/", "scripts/", ".sh"},
		{"../scripts/", "scripts/", ".sh"},
		{"bash skills/", "skills/", ".sh"},
		{"sh skills/", "skills/", ".sh"},
		{"skills/", "skills/", ".sh"},
	}
	for _, p := range prefixes {
		if len(cmd) > len(p.rawPfx) && strings.HasPrefix(cmd, p.rawPfx) {
			tok := firstNonWsToken(cmd[len(p.rawPfx):])
			if len(tok) > len(p.ext) && strings.HasSuffix(tok, p.ext) {
				return p.treePfx + tok
			}
			return ""
		}
	}
	return ""
}

// RewriteAgyHookCommands rewrites validated `go run` hook commands in `hooks.json`
// to execute pre-compiled binaries mapped by `compiledBins` (treeRel -> `.agents/`-relative
// binary path such as `./bin/scripts__check`), preserving any trailing CLI arguments.
func RewriteAgyHookCommands(src string, compiledBins map[string]string) (string, error) {
	if len(compiledBins) == 0 {
		return src, nil
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(src), &root); err != nil {
		return "", err
	}
	rewriteHandler := func(h map[string]any) {
		cmd, ok := h["command"].(string)
		if !ok {
			return
		}
		target := ExtractAgyHookScriptTarget(cmd)
		binPath, compiled := compiledBins[target]
		if !compiled || target == "" {
			return
		}
		// Preserve any trailing CLI arguments after the script token.
		rest := extractHookTrailingArgs(cmd)
		if rest != "" {
			h["command"] = binPath + " " + rest
		} else {
			h["command"] = binPath
		}
	}
	for _, specAny := range root {
		specObj, ok := specAny.(map[string]any)
		if !ok {
			continue
		}
		for ev, evVal := range specObj {
			arr, ok := evVal.([]any)
			if !ok {
				continue
			}
			switch ev {
			case "PreToolUse", "PostToolUse":
				for _, gAny := range arr {
					gObj, ok := gAny.(map[string]any)
					if !ok {
						continue
					}
					if hs, ok := gObj["hooks"].([]any); ok {
						for _, hAny := range hs {
							if hObj, ok := hAny.(map[string]any); ok {
								rewriteHandler(hObj)
							}
						}
					}
				}
			case "SessionStart", "PreInvocation", "PostInvocation", "Stop":
				for _, hAny := range arr {
					if hObj, ok := hAny.(map[string]any); ok {
						rewriteHandler(hObj)
					}
				}
			}
		}
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out) + "\n", nil
}

func extractHookTrailingArgs(cmd string) string {
	for _, pfx := range []string{"go run ../scripts/", "go run skills/"} {
		if strings.HasPrefix(cmd, pfx) {
			after := cmd[len(pfx):]
			tok := firstNonWsToken(after)
			return strings.TrimSpace(after[len(tok):])
		}
	}
	return ""
}

func hasDuplicateKeys(fields []OrderedJSONField) bool {
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if _, dup := seen[f.Key]; dup {
			return true
		}
		seen[f.Key] = struct{}{}
	}
	return false
}

func findField(fields []OrderedJSONField, key string) (OrderedJSONVal, bool) {
	for _, f := range fields {
		if f.Key == key {
			return f.Val, true
		}
	}
	return OrderedJSONVal{}, false
}

// CheckAgyHooks parses src as JSON and validates it against the Antigravity hooks schema.
func CheckAgyHooks(hooksFile, src string, treeScripts map[string]struct{}) []string {
	doc, err := ParseOrderedJSON(src)
	if err != nil {
		return []string{fmt.Sprintf("%s is not valid JSON: %v", hooksFile, err)}
	}
	return ValidateAgyHooksAST(doc, treeScripts)
}
