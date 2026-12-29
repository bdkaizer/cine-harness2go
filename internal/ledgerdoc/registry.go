package ledgerdoc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// MaxLedgerBytes caps the size of any ledger file read by a [Registry].
const MaxLedgerBytes = 4 << 20

// CanonicalRepos lists the seven cine-family repositories a [Registry]
// accepts by default.
var CanonicalRepos = []string{
	"cine-dock", "cine-domain", "cine-fx", "cine-harness2go",
	"cine-tools", "staged", "staged-tools",
}

// Registry confines ledger access to named repositories under a single root
// directory. A Registry is immutable after construction and safe for
// concurrent use; backlog writes are serialised per file by
// [Registry.UpdateBacklog].
type Registry struct {
	root      string
	repos     []string
	overrides map[string]string
}

// NewRegistry returns a registry rooted at root (made absolute) accepting the
// given repository names; nil names selects [CanonicalRepos]. Names must be
// single path segments.
func NewRegistry(root string, names []string) (*Registry, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("ledgerdoc: empty repos root")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("ledgerdoc: resolve repos root: %w", err)
	}
	if names == nil {
		names = CanonicalRepos
	}
	clean := make([]string, 0, len(names))
	for _, n := range names {
		if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) {
			return nil, fmt.Errorf("ledgerdoc: invalid repo name %q", n)
		}
		clean = append(clean, n)
	}
	slices.Sort(clean)
	return &Registry{root: abs, repos: clean}, nil
}

// Root returns the absolute repositories root.
func (r *Registry) Root() string { return r.root }

// Repos returns the sorted accepted repository names.
func (r *Registry) Repos() []string { return slices.Clone(r.repos) }

// WithOverride returns a copy of r where repo resolves to dir instead of
// filepath.Join(r.root, repo). This lets an isolated worker rollout serve
// plan/backlog/ci.run against its own unpacked checkout while still serving
// sibling repos (such as cine-domain) from r.root.
func (r *Registry) WithOverride(repo, dir string) (*Registry, error) {
	if !slices.Contains(r.repos, repo) {
		return nil, fmt.Errorf("%w: %q", ErrUnknownRepo, repo)
	}
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("%w: empty override dir for %s", ErrUnsafeLedger, repo)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("ledgerdoc: resolve override %s: %w", dir, err)
	}
	ov := make(map[string]string, len(r.overrides)+1)
	for k, v := range r.overrides {
		ov[k] = v
	}
	ov[repo] = abs
	return &Registry{root: r.root, repos: slices.Clone(r.repos), overrides: ov}, nil
}

// RepoDir returns the absolute directory of repo, or [ErrUnknownRepo].
func (r *Registry) RepoDir(repo string) (string, error) {
	if !slices.Contains(r.repos, repo) {
		return "", fmt.Errorf("%w: %q", ErrUnknownRepo, repo)
	}
	dir := filepath.Join(r.root, repo)
	if ov, ok := r.overrides[repo]; ok && ov != "" {
		dir = ov
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("%w: %q not checked out under %s", ErrUnknownRepo, repo, dir)
	}
	return dir, nil
}

// ledgerPath returns the first existing regular, non-symlink candidate file.
func (r *Registry) ledgerPath(repo string, candidates ...string) (string, error) {
	dir, err := r.RepoDir(repo)
	if err != nil {
		return "", err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("ledgerdoc: resolve %s: %w", dir, err)
	}
	for _, rel := range candidates {
		p := filepath.Join(dir, rel)
		st, lErr := os.Lstat(p)
		if lErr != nil {
			continue
		}
		if !st.Mode().IsRegular() {
			return "", fmt.Errorf("%w: %s is not a regular file", ErrUnsafeLedger, p)
		}
		// Reject symlinked intermediate directories (e.g. docs -> /elsewhere).
		real, rErr := filepath.EvalSymlinks(p)
		if rErr != nil {
			return "", fmt.Errorf("ledgerdoc: resolve %s: %w", p, rErr)
		}
		if relReal, relErr := filepath.Rel(realDir, real); relErr != nil || !filepath.IsLocal(relReal) {
			return "", fmt.Errorf("%w: %s escapes repository", ErrUnsafeLedger, p)
		}
		return p, nil
	}
	return "", fmt.Errorf("%w: %s in %s", ErrLedgerMissing, strings.Join(candidates, " or "), repo)
}

func readCapped(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ledgerdoc: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxLedgerBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ledgerdoc: read %s: %w", path, err)
	}
	if len(data) > MaxLedgerBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrUnsafeLedger, path, MaxLedgerBytes)
	}
	return data, nil
}

// BacklogPath returns the path of repo's `docs/REVIEW_BACKLOG.md`.
func (r *Registry) BacklogPath(repo string) (string, error) {
	return r.ledgerPath(repo, filepath.Join("docs", "REVIEW_BACKLOG.md"))
}

// PlanPath returns the path of repo's `PLAN.md` (preferred) or `docs/PLAN.md`.
func (r *Registry) PlanPath(repo string) (string, error) {
	return r.ledgerPath(repo, "PLAN.md", filepath.Join("docs", "PLAN.md"))
}

// ReadBacklog parses repo's backlog.
func (r *Registry) ReadBacklog(repo string) (*Doc, error) {
	p, err := r.BacklogPath(repo)
	if err != nil {
		return nil, err
	}
	data, err := readCapped(p)
	if err != nil {
		return nil, err
	}
	return Parse(data), nil
}

// ReadPlan returns the raw contents of repo's plan.
func (r *Registry) ReadPlan(repo string) (path string, data []byte, err error) {
	p, err := r.PlanPath(repo)
	if err != nil {
		return "", nil, err
	}
	data, err = readCapped(p)
	return p, data, err
}

// ReadFile reads a file at rel inside repo, rejecting traversal outside the
// repository and non-regular files.
func (r *Registry) ReadFile(repo, rel string) ([]byte, error) {
	if filepath.IsAbs(rel) || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("%w: %q", ErrUnsafeLedger, rel)
	}
	p, err := r.ledgerPath(repo, rel)
	if err != nil {
		return nil, err
	}
	return readCapped(p)
}

// UpdateBacklog applies fn to repo's parsed backlog under a cross-process
// lock and atomically rewrites the file when fn returns nil. The lock file
// lives in a private per-user directory (mode 0700) outside the repository so
// the working tree stays clean and other local users cannot pre-create it.
func (r *Registry) UpdateBacklog(ctx context.Context, repo string, fn func(*Doc) error) error {
	p, err := r.BacklogPath(repo)
	if err != nil {
		return err
	}
	lockDir, err := lockDirectory()
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(p))
	lock := filepath.Join(lockDir, "ledger-"+hex.EncodeToString(sum[:8])+".lock")
	return fsx.WithFlock(ctx, lock, func() error {
		data, rErr := readCapped(p)
		if rErr != nil {
			return rErr
		}
		st, sErr := os.Lstat(p)
		if sErr != nil {
			return fmt.Errorf("ledgerdoc: stat %s: %w", p, sErr)
		}
		doc := Parse(data)
		if fErr := fn(doc); fErr != nil {
			return fErr
		}
		return fsx.AtomicWrite(p, doc.Render(), st.Mode().Perm())
	})
}

// lockDirectory returns a private per-user lock directory, preferring
// $XDG_RUNTIME_DIR and falling back to the user cache directory.
func lockDirectory() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		c, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("ledgerdoc: lock dir: %w", err)
		}
		base = c
	}
	dir := filepath.Join(base, "charness2go-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("ledgerdoc: create lock dir: %w", err)
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("ledgerdoc: stat lock dir: %w", err)
	}
	if !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%w: lock dir %s must be a private directory", ErrUnsafeLedger, dir)
	}
	return dir, nil
}
