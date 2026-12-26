// Package workspace isolates each task in its own git worktree and merges
// finished work into one integration branch. Your checked-out branch is never touched.
package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type Repo struct {
	Root        string // main checkout
	RunID       string
	Base        string // commit the run started from
	Integration string // branch name
	IntegDir    string // worktree holding the integration branch
	worktrees   string
	// mu serialises every operation that changes git metadata: creating and
	// removing worktrees, and merging into integration. Git guards these with
	// lock files, so concurrent calls from parallel workers fail at random.
	// They take milliseconds; the agents themselves still run in parallel.
	// The lock is per repository, not per run, because the factory runs
	// several items' pipelines on one repository at once.
	mu *sync.Mutex
}

var (
	rootLocksMu sync.Mutex
	rootLocks   = map[string]*sync.Mutex{}
)

// rootLock returns the git-metadata lock shared by every run in root.
func rootLock(root string) *sync.Mutex {
	rootLocksMu.Lock()
	defer rootLocksMu.Unlock()
	if m, ok := rootLocks[root]; ok {
		return m
	}
	m := &sync.Mutex{}
	rootLocks[root] = m
	return m
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Open prepares a run: records the base commit, creates the integration
// branch and its worktree under .relay/ (excluded from git status).
func Open(ctx context.Context, dir, runID string) (*Repo, error) {
	if dirty, _ := git(ctx, dir, "status", "--porcelain", "--untracked-files=no"); dirty != "" {
		return nil, fmt.Errorf("working tree has uncommitted changes; commit or stash first (relay starts from HEAD)")
	}
	return OpenAt(ctx, dir, runID, "HEAD")
}

// OpenAt is Open starting from ref instead of HEAD. The factory uses it to
// build a rework on top of the previous attempt's integration branch. It
// works from a commit in its own worktree, so uncommitted edits in the
// checkout do not matter.
func OpenAt(ctx context.Context, dir, runID, ref string) (*Repo, error) {
	root, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	base, err := git(ctx, root, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		if ref == "HEAD" {
			return nil, fmt.Errorf("repository has no commits: %w", err)
		}
		return nil, fmt.Errorf("cannot start from %s: %w", ref, err)
	}
	if err := exclude(root, ".relay/"); err != nil {
		return nil, err
	}
	r := &Repo{Root: root, RunID: runID, Base: base, mu: rootLock(root),
		Integration: "relay/" + runID + "/integration",
		worktrees:   filepath.Join(root, ".relay", "runs", runID, "wt")}
	r.IntegDir = filepath.Join(r.worktrees, "integration")
	r.mu.Lock()
	_, err = git(ctx, root, "worktree", "add", "-b", r.Integration, r.IntegDir, base)
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return r, nil
}

func exclude(root, pattern string) error {
	gitDir, err := git(context.Background(), root, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(root, gitDir)
	}
	p := filepath.Join(gitDir, "info", "exclude")
	data, _ := os.ReadFile(p)
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(l) == pattern {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString("\n" + pattern + "\n"); err != nil {
		_ = f.Close() // the write error is what matters
		return err
	}
	return f.Close()
}

// Reopen attaches to an existing run's integration branch, for resuming.
// The base commit is read from the run's record, since HEAD may have moved.
func Reopen(ctx context.Context, dir, runID, base string) (*Repo, error) {
	root, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	r := &Repo{Root: root, RunID: runID, Base: base, mu: rootLock(root),
		Integration: "relay/" + runID + "/integration",
		worktrees:   filepath.Join(root, ".relay", "runs", runID, "wt")}
	r.IntegDir = filepath.Join(r.worktrees, "integration")
	if _, err := git(ctx, root, "rev-parse", "--verify", r.Integration); err != nil {
		return nil, fmt.Errorf("run %s has no integration branch; nothing landed, so start a new run: %w", runID, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = os.RemoveAll(r.worktrees)              // worktrees an interrupted run left behind...
	_, _ = git(ctx, root, "worktree", "prune") // ...and git's record of them
	if _, err := git(ctx, root, "worktree", "add", r.IntegDir, r.Integration); err != nil {
		return nil, err
	}
	return r, nil
}

// RunDir is where logs and the ledger for this run live.
func (r *Repo) RunDir() string { return filepath.Join(r.Root, ".relay", "runs", r.RunID) }

// Tip is the current integration commit.
func (r *Repo) Tip(ctx context.Context) (string, error) {
	return git(ctx, r.IntegDir, "rev-parse", "HEAD")
}

// NewTask creates a fresh worktree for a task, branched from the integration tip.
// name must be unique within the run (include the attempt for retries).
func (r *Repo) NewTask(ctx context.Context, name string) (dir, branch string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tip, err := git(ctx, r.IntegDir, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	branch = "relay/" + r.RunID + "/" + name
	dir = filepath.Join(r.worktrees, name)
	// A resumed run may find this task's branch from an interrupted attempt.
	// Nothing on it was merged (landed tasks are not rerun), so start fresh.
	_, _ = git(ctx, r.Root, "branch", "-D", branch)
	if _, err := git(ctx, r.Root, "worktree", "add", "-b", branch, dir, tip); err != nil {
		return "", "", err
	}
	return dir, branch, nil
}

// Commit stages everything in dir and commits. Returns false if there was nothing to commit.
func Commit(ctx context.Context, dir, message string) (bool, error) {
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return false, err
	}
	if st, _ := git(ctx, dir, "status", "--porcelain"); st == "" {
		return false, nil
	}
	_, err := git(ctx, dir, "commit", "-q", "-m", message)
	return err == nil, err
}

// Merge merges a task branch into integration. On conflict it aborts and
// returns ErrConflict so the task can be redone on the new tip.
func (r *Repo) Merge(ctx context.Context, branch, message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := git(ctx, r.IntegDir, "merge", "--no-ff", "-q", "-m", message, branch); err != nil {
		files, _ := git(ctx, r.IntegDir, "diff", "--name-only", "--diff-filter=U")
		_, _ = git(ctx, r.IntegDir, "merge", "--abort")
		return &ConflictError{Files: strings.Fields(files), err: err}
	}
	return nil
}

// ConflictError is a merge that conflicted. Files are the conflicting paths.
type ConflictError struct {
	Files []string
	err   error
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("merge conflict in %s: %v", strings.Join(e.Files, ", "), e.err)
}
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// AddedLines lists, per file, the non-trivial lines a branch's last commit
// added relative to its parent. They are the fingerprint used to check that
// a task's change survived later merges.
func (r *Repo) AddedLines(ctx context.Context, branch string) (map[string][]string, error) {
	out, err := git(ctx, r.Root, "diff", "--unified=0", "--no-color", "--no-renames", branch+"^1", branch)
	if err != nil {
		return nil, err
	}
	added := map[string][]string{}
	file := ""
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "+") && file != "/dev/null":
			if l := strings.TrimSpace(line[1:]); len(l) >= 4 {
				added[file] = append(added[file], l)
			}
		}
	}
	return added, nil
}

// IntegFile reads a file at the integration tip; "" if it does not exist.
func (r *Repo) IntegFile(ctx context.Context, path string) string {
	out, err := git(ctx, r.IntegDir, "show", "HEAD:"+path)
	if err != nil {
		return ""
	}
	return out
}

var ErrConflict = fmt.Errorf("merge conflict")

// MergeMessage is the merge commit message for a task. Its Relay-Task trailer
// is how Landed recognises the merge later, even if relay died before it
// could record the outcome anywhere else.
func MergeMessage(round int, id, title string) string {
	return fmt.Sprintf("Merge relay task %s: %s\n\nRelay-Task: %d/%s", id, title, round, id)
}

// Landed reports which tasks have a merge commit on the integration branch,
// keyed "round/id". Git is the source of truth for what landed: a checkpoint
// can lag behind a merge, a commit cannot.
func (r *Repo) Landed(ctx context.Context) (map[string]bool, error) {
	out, err := git(ctx, r.IntegDir, "log", "--format=%B", r.Base+"..HEAD")
	if err != nil {
		return nil, err
	}
	landed := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if key, ok := strings.CutPrefix(strings.TrimSpace(line), "Relay-Task: "); ok {
			landed[key] = true
		}
	}
	return landed, nil
}

// Diff returns the integration diff against the run's base.
func (r *Repo) Diff(ctx context.Context) (string, error) {
	return git(ctx, r.IntegDir, "diff", r.Base+"..HEAD")
}

// DiffStat is a short summary for logs.
func (r *Repo) DiffStat(ctx context.Context) (string, error) {
	return git(ctx, r.IntegDir, "diff", "--stat", r.Base+"..HEAD")
}

// Files lists tracked files, for the planner's map of the repo.
func (r *Repo) Files(ctx context.Context) (string, error) {
	return git(ctx, r.IntegDir, "ls-files")
}

// RemoveWorktree drops a task worktree but keeps its branch for inspection.
func (r *Repo) RemoveWorktree(ctx context.Context, dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _ = git(ctx, r.Root, "worktree", "remove", "--force", dir)
}

// Close removes all worktrees for the run. Task branches stay for inspection;
// the integration branch is deleted only if nothing landed on it.
func (r *Repo) Close(ctx context.Context) {
	tip, _ := r.Tip(ctx)
	r.RemoveWorktree(ctx, r.IntegDir)
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _ = git(ctx, r.Root, "worktree", "prune")
	if tip == r.Base {
		_, _ = git(ctx, r.Root, "branch", "-D", r.Integration)
	}
}

// Changed lists files in dir that differ from HEAD, including new files, as
// paths relative to the checkout. Used to scope gates to a task's changes.
func Changed(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=all", "-z")
	cmd.Dir = dir
	raw, err := cmd.Output() // raw: the first entry may start with a space
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	return parsePorcelainZ(string(raw)), nil
}

// parsePorcelainZ reads `git status --porcelain -z`: entries are "XY path",
// NUL-separated; a rename or copy is followed by an extra entry holding the
// original path, which is skipped.
func parsePorcelainZ(out string) []string {
	var files []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if e[0] == 'R' || e[0] == 'C' {
			i++ // the next entry is the source path
		}
	}
	return files
}

// Checkout adds a detached worktree of ref at dir, for a factory stage that
// reads the code (a review, a gate) without touching any branch. Remove it
// with Uncheckout.
func Checkout(ctx context.Context, root, dir, ref string) error {
	if err := exclude(root, ".relay/"); err != nil {
		return err
	}
	m := rootLock(root)
	m.Lock()
	defer m.Unlock()
	_, err := git(ctx, root, "worktree", "add", "--detach", dir, ref)
	return err
}

// Uncheckout removes a worktree added by Checkout.
func Uncheckout(ctx context.Context, root, dir string) {
	m := rootLock(root)
	m.Lock()
	defer m.Unlock()
	_, _ = git(ctx, root, "worktree", "remove", "--force", dir)
	_, _ = git(ctx, root, "worktree", "prune")
}

// DiffRange is git diff a..b in root.
func DiffRange(ctx context.Context, root, a, b string) (string, error) {
	return git(ctx, root, "diff", a+".."+b)
}

// Head is the commit HEAD points at in root.
func Head(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "HEAD")
}

// Resolve is the commit ref points at in root.
func Resolve(ctx context.Context, root, ref string) (string, error) {
	return git(ctx, root, "rev-parse", "--verify", ref+"^{commit}")
}

// Root is the top of the checkout containing dir.
func Root(ctx context.Context, dir string) (string, error) {
	return git(ctx, dir, "rev-parse", "--show-toplevel")
}

// CheckoutNew adds a worktree at dir on a new branch started from ref.
func CheckoutNew(ctx context.Context, root, dir, branch, ref string) error {
	if err := exclude(root, ".relay/"); err != nil {
		return err
	}
	m := rootLock(root)
	m.Lock()
	defer m.Unlock()
	_, err := git(ctx, root, "worktree", "add", "-b", branch, dir, ref)
	return err
}

// CommitAll commits every change in dir, if there are any, as the
// repository's configured author or, without one, as relay. It reports
// whether a commit was made.
func CommitAll(ctx context.Context, dir, message string) (bool, error) {
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := git(ctx, dir, "diff", "--cached", "--quiet"); err == nil {
		return false, nil
	}
	args := []string{"commit", "-q", "-m", message}
	if name, _ := git(ctx, dir, "config", "user.name"); name == "" {
		args = append([]string{"-c", "user.name=relay", "-c", "user.email=relay@localhost"}, args...)
	}
	_, err := git(ctx, dir, args...)
	return err == nil, err
}

// Files lists the checkout's files the way git sees them: tracked files plus
// untracked ones that are not ignored, so .env files and build output stay
// out. Paths use forward slashes.
func Files(ctx context.Context, root string) ([]string, error) {
	out, err := git(ctx, root, "ls-files", "-co", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	seen := map[string]bool{}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	return files, nil
}

// ChangedFiles lists the paths that differ between two commits.
func ChangedFiles(ctx context.Context, root, a, b string) ([]string, error) {
	out, err := git(ctx, root, "diff", "--name-only", a+".."+b)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}
