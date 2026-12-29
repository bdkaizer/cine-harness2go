// Package ledgerdoc parses and rewrites the cine-family project ledgers
// (`docs/REVIEW_BACKLOG.md` `## Deferred` / `## Resolved` sections and
// `PLAN.md`) and confines all access to a fixed registry of repositories.
//
// Backlog items are level-3 headings of the form
//
//	### <ID> · <Severity> · <Title>
//
// followed by a free-form Markdown body. Sections other than `## Deferred`
// and `## Resolved` are preserved byte-for-byte; the two managed sections are
// re-rendered in a canonical layout on every write, so the first write to a
// legacy file may normalise its formatting once (CRLF line endings are also
// normalised to LF). Rendering is idempotent:
// Parse(Render(d)).Render() == Render(d).
//
// A *Doc is not safe for concurrent mutation; callers serialise writes (see
// [Registry.UpdateBacklog], which holds a cross-process file lock).
package ledgerdoc

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Section names managed by this package.
const (
	SectionDeferred = "Deferred"
	SectionResolved = "Resolved"
)

// MaxBodyBytes caps the Markdown body of a single deferred item.
const MaxBodyBytes = 8 << 10

// Sentinel errors returned by mutating operations; inspect with errors.Is.
var (
	ErrInvalidItem   = errors.New("ledgerdoc: invalid item")
	ErrDuplicateID   = errors.New("ledgerdoc: duplicate item id")
	ErrItemNotFound  = errors.New("ledgerdoc: item not found")
	ErrInvalidRef    = errors.New("ledgerdoc: invalid resolution reference")
	ErrUnknownRepo   = errors.New("ledgerdoc: unknown repository")
	ErrUnsafeLedger  = errors.New("ledgerdoc: unsafe ledger path")
	ErrLedgerMissing = errors.New("ledgerdoc: ledger file not found")
)

var (
	idRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	refRe = regexp.MustCompile(`^[A-Za-z0-9#][A-Za-z0-9#._/@:+-]{0,127}$`)
	// placeholderRe matches only the known empty-section placeholders.
	placeholderRe = regexp.MustCompile(`(?i)^_(none recorded|no open deferred items|none)\._$`)
)

const deferredPlaceholder = "_No open deferred items._"

// Item is one backlog entry.
type Item struct {
	ID       string `json:"id"`
	Severity string `json:"severity,omitempty"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	heading  string // original heading text (after "### "), preserved on render
}

// Heading returns the canonical heading text (without the leading "### ").
func (it Item) Heading() string {
	if it.heading != "" {
		return it.heading
	}
	id := "`" + it.ID + "`"
	if it.Severity != "" {
		return id + " · " + it.Severity + " · " + it.Title
	}
	return id + " · " + it.Title
}

type section struct {
	heading string   // full heading line ("## ..."); empty for the preamble
	raw     []string // verbatim lines for unmanaged sections
	managed bool
	intro   []string // managed: lines before the first "### "
	items   []Item
	rule    bool // managed: section ended with a "---" separator
}

// Doc is a parsed REVIEW_BACKLOG.md.
type Doc struct {
	sections []*section
}

// Parse parses a backlog document. It never fails on unrecognised Markdown;
// unknown content is preserved verbatim.
func Parse(data []byte) *Doc {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	d := &Doc{}
	cur := &section{}
	d.sections = append(d.sections, cur)
	inFence := false
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(ln, "## ") {
			cur = &section{heading: ln}
			d.sections = append(d.sections, cur)
			continue
		}
		cur.raw = append(cur.raw, ln)
	}
	for _, s := range d.sections {
		if name := managedName(s.heading); name != "" {
			s.managed = true
			parseManaged(s)
		}
	}
	return d
}

func managedName(heading string) string {
	if !strings.HasPrefix(heading, "## ") {
		return ""
	}
	h := strings.TrimSpace(strings.TrimPrefix(heading, "## "))
	switch {
	case strings.EqualFold(h, SectionDeferred):
		return SectionDeferred
	case strings.EqualFold(h, SectionResolved):
		return SectionResolved
	}
	return ""
}

func parseManaged(s *section) {
	lines := trimBlank(s.raw)
	if n := len(lines); n > 0 && strings.TrimSpace(lines[n-1]) == "---" {
		s.rule = true
		lines = trimBlank(lines[:n-1])
	}
	var cur *Item
	var body []string
	flush := func() {
		if cur != nil {
			cur.Body = strings.Join(trimBlank(body), "\n")
			s.items = append(s.items, *cur)
		}
	}
	inFence := false
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(ln, "### ") {
			flush()
			it := parseHeading(strings.TrimPrefix(ln, "### "))
			cur, body = &it, nil
			continue
		}
		if cur == nil {
			s.intro = append(s.intro, ln)
		} else {
			body = append(body, ln)
		}
	}
	flush()
	s.intro = trimBlank(s.intro)
	s.raw = nil
}

func parseHeading(h string) Item {
	h = strings.TrimSpace(h)
	parts := strings.Split(h, " · ")
	it := Item{heading: h}
	clean := func(s string) string { return strings.Trim(strings.TrimSpace(s), "`") }
	switch len(parts) {
	case 1:
		// Grouping headings such as "### Wave 1 — ..." carry no ID and never
		// take part in duplicate checks or Resolve.
		it.Title = h
	case 2:
		it.ID, it.Title = clean(parts[0]), strings.TrimSpace(parts[1])
	default:
		it.ID = clean(parts[0])
		it.Severity = strings.TrimSpace(parts[1])
		it.Title = strings.TrimSpace(strings.Join(parts[2:], " · "))
	}
	return it
}

func trimBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func (d *Doc) find(name string) *section {
	for _, s := range d.sections {
		if s.managed && managedName(s.heading) == name {
			return s
		}
	}
	return nil
}

func (d *Doc) ensure(name string) *section {
	if s := d.find(name); s != nil {
		return s
	}
	s := &section{heading: "## " + name, managed: true, rule: true}
	if name == SectionDeferred {
		// Insert Deferred before an existing Resolved section to keep the canonical order.
		if r := d.find(SectionResolved); r != nil {
			for i, cand := range d.sections {
				if cand == r {
					d.sections = append(d.sections[:i], append([]*section{s}, d.sections[i:]...)...)
					return s
				}
			}
		}
	}
	d.sections = append(d.sections, s)
	return s
}

// Items returns a copy of the items in the named managed section (nil when
// the section is absent).
func (d *Doc) Items(name string) []Item {
	s := d.find(name)
	if s == nil {
		return nil
	}
	out := make([]Item, len(s.items))
	copy(out, s.items)
	return out
}

func (d *Doc) hasID(id string) bool {
	for _, name := range []string{SectionDeferred, SectionResolved} {
		if s := d.find(name); s != nil {
			for _, it := range s.items {
				if it.ID != "" && strings.EqualFold(it.ID, id) {
					return true
				}
			}
		}
	}
	return false
}

func validLine(field, v string, maxLen int, required bool) error {
	if required && strings.TrimSpace(v) == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalidItem, field)
	}
	if len(v) > maxLen || !utf8.ValidString(v) {
		return fmt.Errorf("%w: %s too long or not UTF-8", ErrInvalidItem, field)
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: %s contains control characters", ErrInvalidItem, field)
		}
	}
	if strings.Contains(v, " · ") || (field == "severity" && strings.Contains(v, "`")) {
		return fmt.Errorf("%w: %s contains reserved separator", ErrInvalidItem, field)
	}
	return nil
}

// ValidateItem reports whether it may be appended to a ledger. IDs must
// match `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`; severity and title must be
// single-line; the body must be valid UTF-8, at most [MaxBodyBytes], and must
// not contain level-2/level-3 headings or code fences that would corrupt the
// document structure.
func ValidateItem(it Item) error {
	if !idRe.MatchString(it.ID) {
		return fmt.Errorf("%w: id %q must match %s", ErrInvalidItem, it.ID, idRe)
	}
	if err := validLine("severity", it.Severity, 64, false); err != nil {
		return err
	}
	if err := validLine("title", it.Title, 200, true); err != nil {
		return err
	}
	if len(it.Body) > MaxBodyBytes || !utf8.ValidString(it.Body) {
		return fmt.Errorf("%w: body too long or not UTF-8", ErrInvalidItem)
	}
	for ln := range strings.SplitSeq(it.Body, "\n") {
		t := strings.TrimRight(ln, "\r")
		if strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") || strings.HasPrefix(strings.TrimSpace(t), "```") || strings.TrimSpace(t) == "---" {
			return fmt.Errorf("%w: body may not contain section headings, code fences, or rules", ErrInvalidItem)
		}
	}
	return nil
}

// Defer appends it to `## Deferred`, creating the section when absent.
// It returns [ErrInvalidItem] or [ErrDuplicateID] without modifying d.
func (d *Doc) Defer(it Item) error {
	it.heading = ""
	it.Body = strings.TrimSpace(strings.ReplaceAll(it.Body, "\r\n", "\n"))
	if err := ValidateItem(it); err != nil {
		return err
	}
	if d.hasID(it.ID) {
		return fmt.Errorf("%w: %s", ErrDuplicateID, it.ID)
	}
	s := d.ensure(SectionDeferred)
	s.intro = dropPlaceholders(s.intro)
	s.items = append(s.items, it)
	return nil
}

// Resolve moves the deferred item id to the first item position of
// `## Resolved` (after any intro text or tables), appending a
// `**Resolved:** <ref>` line. ref must be a PR number, commit, or branch
// (`^[A-Za-z0-9#][A-Za-z0-9#._/@:+-]{0,127}$`).
func (d *Doc) Resolve(id, ref string) error {
	if !refRe.MatchString(ref) {
		return fmt.Errorf("%w: %q", ErrInvalidRef, ref)
	}
	def := d.find(SectionDeferred)
	if def == nil {
		return fmt.Errorf("%w: %s", ErrItemNotFound, id)
	}
	idx := -1
	for i, it := range def.items {
		if it.ID != "" && strings.EqualFold(it.ID, id) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: %s", ErrItemNotFound, id)
	}
	it := def.items[idx]
	def.items = append(def.items[:idx:idx], def.items[idx+1:]...)
	note := "**Resolved:** `" + ref + "`"
	if it.Body == "" {
		it.Body = note
	} else {
		it.Body += "\n\n" + note
	}
	res := d.ensure(SectionResolved)
	res.intro = dropPlaceholders(res.intro)
	res.items = append([]Item{it}, res.items...)
	return nil
}

func dropPlaceholders(lines []string) []string {
	out := lines[:0:0]
	for _, ln := range lines {
		if placeholderRe.MatchString(strings.TrimSpace(ln)) {
			continue
		}
		out = append(out, ln)
	}
	return trimBlank(out)
}

// Render serialises d. Unmanaged sections are emitted verbatim; managed
// sections are emitted canonically. The output always ends with one newline.
func (d *Doc) Render() []byte {
	var b strings.Builder
	for i, s := range d.sections {
		if i > 0 {
			if s.managed && b.Len() > 0 && !strings.HasSuffix(b.String(), "\n\n") {
				b.WriteByte('\n')
			}
			b.WriteString(s.heading)
			b.WriteByte('\n')
		}
		if !s.managed {
			for _, ln := range s.raw {
				b.WriteString(ln)
				b.WriteByte('\n')
			}
			continue
		}
		b.WriteByte('\n')
		intro := s.intro
		if len(s.items) == 0 && len(intro) == 0 && managedName(s.heading) == SectionDeferred {
			intro = []string{deferredPlaceholder}
		}
		if len(intro) > 0 {
			b.WriteString(strings.Join(intro, "\n"))
			b.WriteString("\n\n")
		}
		for _, it := range s.items {
			b.WriteString("### ")
			b.WriteString(it.Heading())
			b.WriteString("\n\n")
			if it.Body != "" {
				b.WriteString(it.Body)
				b.WriteString("\n\n")
			}
		}
		if s.rule {
			b.WriteString("---\n\n")
		}
	}
	out := strings.TrimRight(b.String(), "\n") + "\n"
	return []byte(out)
}
