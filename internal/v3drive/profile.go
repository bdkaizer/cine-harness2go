package v3drive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// WorkspaceProfile defines one rolling Workflow v3 bundle/SCIP/SpannerCG pack
// group (e.g., "cine" for the 7 cine-family repos, or "goforge" for the
// segregated upstream forks goplus-cmplt and gosmt-cmplt). Splitting packs keeps
// every rolling archive comfortably below [DefaultMaxArchiveBytes] (10 MB).
type WorkspaceProfile struct {
	Name            string
	Repos           []string
	ArchiveFilename string
	SCIPFilename    string
	GraphDirName    string
}

// DefaultGoForgeRepos returns a fresh copy of the GoForge fork repository names
// packed in the segregated "goforge" Workflow v3 profile.
func DefaultGoForgeRepos() []string {
	return []string{
		"goplus-cmplt",
		"gosmt-cmplt",
	}
}

// DefaultWorkspaceProfile returns the canonical "cine" [WorkspaceProfile].
func DefaultWorkspaceProfile() WorkspaceProfile {
	return WorkspaceProfile{
		Name:            "cine",
		Repos:           DefaultCineFamilyRepos(),
		ArchiveFilename: "cine-workspace.tar.gz",
		SCIPFilename:    "cine-scip.tar.xz",
		GraphDirName:    "cine-graph-all",
	}
}

// GoForgeWorkspaceProfile returns the segregated "goforge" [WorkspaceProfile]
// for `goplus-cmplt` and `gosmt-cmplt`.
func GoForgeWorkspaceProfile() WorkspaceProfile {
	return WorkspaceProfile{
		Name:            "goforge",
		Repos:           DefaultGoForgeRepos(),
		ArchiveFilename: "goforge-workspace.tar.gz",
		SCIPFilename:    "goforge-scip.tar.xz",
		GraphDirName:    "goforge-graph-all",
	}
}

// LookupWorkspaceProfile resolves a named workspace profile ("cine" or "goforge").
// An empty name resolves to "cine".
func LookupWorkspaceProfile(name string) (WorkspaceProfile, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "cine":
		return DefaultWorkspaceProfile(), true
	case "goforge":
		return GoForgeWorkspaceProfile(), true
	default:
		return WorkspaceProfile{}, false
	}
}

// ProfileForRepo returns the [WorkspaceProfile] owning repo. Unknown repos fall
// back to the default "cine" profile.
func ProfileForRepo(repo string) WorkspaceProfile {
	clean := strings.TrimSpace(repo)
	if slices.Contains(DefaultGoForgeRepos(), clean) {
		return GoForgeWorkspaceProfile()
	}
	return DefaultWorkspaceProfile()
}

// ProfilesForRepos returns the deduplicated [WorkspaceProfile] list covering
// repos in canonical order ("cine", then "goforge").
func ProfilesForRepos(repos []string) []WorkspaceProfile {
	wantCine := false
	wantGoForge := false
	for _, r := range repos {
		if strings.TrimSpace(r) == "" {
			continue
		}
		if ProfileForRepo(r).Name == "goforge" {
			wantGoForge = true
		} else {
			wantCine = true
		}
	}
	var out []WorkspaceProfile
	if wantCine {
		out = append(out, DefaultWorkspaceProfile())
	}
	if wantGoForge {
		out = append(out, GoForgeWorkspaceProfile())
	}
	return out
}

// ArchivePath returns `<gemRoot>/git/in/<ArchiveFilename>`.
func (p WorkspaceProfile) ArchivePath(gemRoot string) string {
	root := strings.TrimSpace(gemRoot)
	if root == "" {
		root = DefaultGemRoot()
	}
	return filepath.Join(root, "git", "in", p.ArchiveFilename)
}

// SCIPPath returns `<gemRoot>/git/in/<SCIPFilename>`.
func (p WorkspaceProfile) SCIPPath(gemRoot string) string {
	root := strings.TrimSpace(gemRoot)
	if root == "" {
		root = DefaultGemRoot()
	}
	return filepath.Join(root, "git", "in", p.SCIPFilename)
}

// DefaultGraphDir returns `$HOME/.local/share/<GraphDirName>` (or empty when
// the user home directory cannot be resolved).
func (p WorkspaceProfile) DefaultGraphDir() string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", p.GraphDirName)
	}
	return ""
}

// RepoCISpec describes how to verify a repository locally or inside GemVM
// without requiring a tracked `scripts/ci.sh` inside segregated upstream forks.
type RepoCISpec struct {
	Label          string
	Bin            string
	Args           []string
	ForceGoWorkOff bool
	DisplayCmd     string
}

// goplusInlineCIScript mirrors goplus-cmplt's upstream `.github/workflows/ci.yml`
// verification steps while keeping the working tree 100% clean (the compiled
// temporary `goplus` binary is placed in $TMPDIR and removed on exit).
const goplusInlineCIScript = `set -euo pipefail
go vet ./...
go build ./...
go test -timeout 20m .
go test -timeout 10m ./cmd/... ./internal/...
tmp_bin="$(mktemp "${TMPDIR:-/tmp}/goplus-ci-XXXXXX")"
trap 'rm -f "$tmp_bin"' EXIT
go build -o "$tmp_bin" ./cmd/goplus
(cd std && "$tmp_bin" gen -check ./... && go vet ./... && go test ./...)
(cd std/algebra/lawtest && go test ./...)`

// ResolveRepoCI determines the verification command for repoDir in priority order:
//  1. `scripts/ci.sh` (canonical cine-family CI gate, with GOWORK=off)
//  2. `scripts/check-all.sh` (e.g. gosmt-cmplt; preserves/unsets GOWORK so the
//     script's built-in sibling `../goplus-cmplt/std` detection works)
//  3. `goplus.toml` + `std/go.mod` (goplus-cmplt multi-module upstream CI)
//
// When none of those match, ok is false.
func ResolveRepoCI(repoDir string) (RepoCISpec, bool) {
	if isRegularFile(filepath.Join(repoDir, "scripts", "ci.sh")) {
		return RepoCISpec{
			Label:          "scripts/ci.sh",
			Bin:            "bash",
			Args:           []string{"scripts/ci.sh"},
			ForceGoWorkOff: true,
			DisplayCmd:     "REQUIRE_LINT=1 GOWORK=off BASH_ENV= bash scripts/ci.sh",
		}, true
	}
	if isRegularFile(filepath.Join(repoDir, "scripts", "check-all.sh")) {
		return RepoCISpec{
			Label:          "scripts/check-all.sh",
			Bin:            "bash",
			Args:           []string{"scripts/check-all.sh"},
			ForceGoWorkOff: false,
			DisplayCmd:     "BASH_ENV= bash scripts/check-all.sh",
		}, true
	}
	if isRegularFile(filepath.Join(repoDir, "goplus.toml")) && isRegularFile(filepath.Join(repoDir, "std", "go.mod")) {
		return RepoCISpec{
			Label:          "goplus-upstream-ci",
			Bin:            "bash",
			Args:           []string{"-c", goplusInlineCIScript},
			ForceGoWorkOff: true,
			DisplayCmd:     "go vet/build/test ./... + std + std/algebra/lawtest",
		}, true
	}
	return RepoCISpec{}, false
}

// BuildRepoCIEnv returns an environment slice derived from baseEnv suitable for
// running spec inside repoDir. When spec.ForceGoWorkOff is true, GOWORK=off is
// enforced. When false (e.g. gosmt-cmplt's `scripts/check-all.sh`), any
// inherited `GOWORK=off` is stripped so the script can auto-wire sibling
// `../goplus-cmplt/std` (while preserving any explicit non-"off" GOWORK path).
func BuildRepoCIEnv(baseEnv []string, spec RepoCISpec) []string {
	env := make([]string, 0, len(baseEnv)+2)
	hasExplicitGoWork := false
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "BASH_ENV=") {
			continue
		}
		if strings.HasPrefix(kv, "GOWORK=") {
			val := strings.TrimSpace(strings.TrimPrefix(kv, "GOWORK="))
			if spec.ForceGoWorkOff {
				continue
			}
			if val == "" || strings.EqualFold(val, "off") {
				continue
			}
			hasExplicitGoWork = true
		}
		env = append(env, kv)
	}
	env = append(env, "BASH_ENV=")
	if spec.ForceGoWorkOff {
		env = append(env, "GOWORK=off")
	} else if !hasExplicitGoWork {
		// Ensure GOWORK is unset (not inherited as "off") so scripts/check-all.sh
		// activates sibling goplus-cmplt/std workspace detection automatically.
		_ = hasExplicitGoWork
	}
	return env
}

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
