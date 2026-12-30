package v3drive

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// TimestampLayout is the canonical UTC timestamp layout embedded in patch filenames.
	TimestampLayout = "20060102-150405Z"
	// AltTimestampLayout is the compact ISO-8601 UTC fallback layout accepted with a warning.
	AltTimestampLayout = "20060102T150405Z"
	// PatchExt is the required filename extension for patch packages.
	PatchExt = ".patch"
	// MetaExt is the filename extension for optional JSON metadata sidecars.
	MetaExt = ".meta.json"
)

var (
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

	branchPrefixes = []string{
		"feat-",
		"fix-",
		"spec-",
		"docs-",
		"chore-",
		"review-",
		"refactor-",
		"test-",
		"ci-",
	}
)

// Metadata holds optional sidecar metadata (`<stem>.meta.json`) exported
// alongside a `.patch` package into `gdrive/gem/git/out/`.
type Metadata struct {
	Version      int       `json:"version"`
	Repo         string    `json:"repo"`
	Branch       string    `json:"branch,omitempty"`
	BaseSHA      string    `json:"base_sha,omitempty"`
	PRTitle      string    `json:"pr_title,omitempty"`
	PRBody       string    `json:"pr_body,omitempty"`
	CIPassed     bool      `json:"ci_passed"`
	CreatedAtUTC time.Time `json:"created_at_utc,omitempty"`
	DispatchID   string    `json:"dispatch_id,omitempty"`
	Origin       string    `json:"origin,omitempty"`
}

// Package describes a validated patch file waiting in the `gem/git/out` outbox.
type Package struct {
	Path                  string    `json:"path"`
	Filename              string    `json:"filename"`
	Repo                  string    `json:"repo"`
	Timestamp             time.Time `json:"timestamp"`
	NonCanonicalTimestamp bool      `json:"non_canonical_timestamp,omitempty"`
	BaseSHA               string    `json:"base_sha"`
	Slug                  string    `json:"slug"`
	MetaPath              string    `json:"meta_path,omitempty"`
	Meta                  *Metadata `json:"meta,omitempty"`
}

// TargetBranch returns the Git branch name for the package.
//
// If a validated sidecar [Metadata] specifies a non-empty Branch, that value is
// used directly. Otherwise, standard role prefixes ("feat-", "fix-", "spec-",
// "docs-", "chore-", "review-", "refactor-", "test-", "ci-") are normalized to
// slash-delimited branch names.
func (p Package) TargetBranch() string {
	if p.Meta != nil && strings.TrimSpace(p.Meta.Branch) != "" {
		return strings.TrimSpace(p.Meta.Branch)
	}
	for _, prefix := range branchPrefixes {
		if strings.HasPrefix(p.Slug, prefix) && len(p.Slug) > len(prefix) {
			return strings.TrimSuffix(prefix, "-") + "/" + strings.TrimPrefix(p.Slug, prefix)
		}
	}
	return p.Slug
}

// SidecarPath returns the expected `.meta.json` sidecar path for a `.patch` path.
func SidecarPath(patchPath string) string {
	return strings.TrimSuffix(patchPath, PatchExt) + MetaExt
}

// ValidateRepoName checks that repo is a safe, single-component repository name
// with no path separators or traversal sequences.
func ValidateRepoName(repo string) error {
	if repo == "" || repo == "." || repo == ".." || strings.ContainsAny(repo, `/\`) {
		return fmt.Errorf("invalid repo name %q", repo)
	}
	if !repoPattern.MatchString(repo) || strings.Contains(repo, "..") {
		return fmt.Errorf("invalid repo name %q", repo)
	}
	return nil
}

// ValidateRef validates a Git branch name or slug against git-check-ref-format
// safety rules, rejecting leading '-', empty components, '..', '//', and any
// slash-delimited component with a leading '.', trailing '.', or trailing '.lock'.
func ValidateRef(ref string) error {
	if ref == "" {
		return errors.New("ref must not be empty")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("ref %q must not start with '-'", ref)
	}
	if !slugPattern.MatchString(ref) {
		return fmt.Errorf("must match %s", slugPattern.String())
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.HasSuffix(ref, "/") {
		return errors.New("contains unsafe git ref sequence")
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, ".lock") {
			return fmt.Errorf("contains unsafe git ref component %q", part)
		}
	}
	return nil
}

// LoadMetadata reads and validates an optional `.meta.json` sidecar file.
// If metaPath does not exist, LoadMetadata returns (nil, nil).
func LoadMetadata(metaPath string) (*Metadata, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read metadata sidecar %q: %w", metaPath, err)
	}
	var m Metadata
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode metadata sidecar %q: %w", metaPath, err)
	}
	if m.Repo != "" {
		if err := ValidateRepoName(m.Repo); err != nil {
			return nil, fmt.Errorf("invalid repo %q in %q: %w", m.Repo, metaPath, err)
		}
	}
	if m.Branch != "" {
		if err := ValidateRef(m.Branch); err != nil {
			return nil, fmt.Errorf("invalid branch %q in %q: %w", m.Branch, metaPath, err)
		}
	}
	if m.BaseSHA != "" && !shaPattern.MatchString(m.BaseSHA) {
		return nil, fmt.Errorf("invalid base_sha %q in %q", m.BaseSHA, metaPath)
	}
	if m.DispatchID != "" && (!repoPattern.MatchString(m.DispatchID) || strings.Contains(m.DispatchID, "..")) {
		return nil, fmt.Errorf("invalid dispatch_id %q in %q", m.DispatchID, metaPath)
	}
	if m.Origin != "" && (!repoPattern.MatchString(m.Origin) || strings.Contains(m.Origin, "..")) {
		return nil, fmt.Errorf("invalid origin %q in %q", m.Origin, metaPath)
	}
	return &m, nil
}

// ParseFilename validates a patch package basename and extracts its metadata.
// Expected format: `<repo>__<YYYYMMDD-HHMMSSZ>__<base-sha7..40>__<branch-slug>.patch`.
func ParseFilename(fullPath string) (Package, error) {
	name := filepath.Base(fullPath)
	if !strings.HasSuffix(name, PatchExt) {
		return Package{}, fmt.Errorf("patch filename %q must end with %s", name, PatchExt)
	}
	stem := strings.TrimSuffix(name, PatchExt)
	parts := strings.Split(stem, "__")
	if len(parts) != 4 {
		return Package{}, fmt.Errorf("patch filename %q must have 4 '__'-delimited fields (<repo>__<ts>__<sha>__<slug>.patch)", name)
	}

	repo, tsRaw, sha, slug := parts[0], parts[1], parts[2], parts[3]
	if err := ValidateRepoName(repo); err != nil {
		return Package{}, fmt.Errorf("invalid repo name %q in %q", repo, name)
	}
	ts, err := time.Parse(TimestampLayout, tsRaw)
	nonCanonicalTS := false
	if err != nil {
		if altTS, altErr := time.Parse(AltTimestampLayout, tsRaw); altErr == nil {
			ts = altTS
			nonCanonicalTS = true
		} else {
			return Package{}, fmt.Errorf("invalid UTC timestamp %q in %q: %w", tsRaw, name, err)
		}
	}
	if !shaPattern.MatchString(sha) {
		return Package{}, fmt.Errorf("invalid base commit SHA %q in %q (want 7..40 lowercase hex chars)", sha, name)
	}
	if err := ValidateRef(slug); err != nil {
		return Package{}, fmt.Errorf("invalid branch slug %q in %q: %w", slug, name, err)
	}

	return Package{
		Path:                  fullPath,
		Filename:              name,
		Repo:                  repo,
		Timestamp:             ts.UTC(),
		NonCanonicalTimestamp: nonCanonicalTS,
		BaseSHA:               sha,
		Slug:                  slug,
	}, nil
}

// ScanDir reads dir and returns all valid `.patch` packages sorted by repository
// and then chronologically by UTC arrival timestamp.
func ScanDir(dir, repoFilter string) ([]Package, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read inbox directory %q: %w", dir, err)
	}

	var pkgs []Package
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), PatchExt) {
			continue
		}
		patchPath := filepath.Join(dir, entry.Name())
		pkg, err := ParseFilename(patchPath)
		if err != nil {
			return nil, err
		}
		if repoFilter != "" && pkg.Repo != repoFilter {
			continue
		}
		metaPath := SidecarPath(patchPath)
		meta, err := LoadMetadata(metaPath)
		if err != nil {
			return nil, err
		}
		if meta != nil {
			if meta.Repo != "" && meta.Repo != pkg.Repo {
				return nil, fmt.Errorf("sidecar %q repo %q does not match patch repo %q", metaPath, meta.Repo, pkg.Repo)
			}
			if meta.BaseSHA != "" && !strings.HasPrefix(meta.BaseSHA, pkg.BaseSHA) && !strings.HasPrefix(pkg.BaseSHA, meta.BaseSHA) {
				return nil, fmt.Errorf("sidecar %q base_sha %q does not match patch base_sha %q", metaPath, meta.BaseSHA, pkg.BaseSHA)
			}
			pkg.MetaPath = metaPath
			pkg.Meta = meta
		}
		pkgs = append(pkgs, pkg)
	}

	sort.Slice(pkgs, func(i, j int) bool {
		if pkgs[i].Repo != pkgs[j].Repo {
			return pkgs[i].Repo < pkgs[j].Repo
		}
		if !pkgs[i].Timestamp.Equal(pkgs[j].Timestamp) {
			return pkgs[i].Timestamp.Before(pkgs[j].Timestamp)
		}
		return pkgs[i].Filename < pkgs[j].Filename
	})
	return pkgs, nil
}
