package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Test Dev"},
		{"config", "user.email", "dev@example.com"},
		{"commit", "-q", "--allow-empty", "-m", "init"},
	} {
		sh(t, dir, args...)
	}
	return dir
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestCloseDropsEmptyIntegrationBranch(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	r, err := Open(ctx, dir, "empty")
	if err != nil {
		t.Fatal(err)
	}
	r.Close(ctx)
	if b := sh(t, dir, "branch", "--list", "relay/*"); b != "" {
		t.Fatalf("empty run left branches: %q", b)
	}
}

func TestTaskCommitMergeAndCleanup(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	r, err := Open(ctx, dir, "run1")
	if err != nil {
		t.Fatal(err)
	}
	wt, branch, err := r.NewTask(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := Commit(ctx, wt, "nothing"); ok {
		t.Fatal("commit with no changes should report false")
	}
	os.WriteFile(filepath.Join(wt, "f.txt"), []byte("x\n"), 0o644)
	if ok, err := Commit(ctx, wt, "add f"); !ok || err != nil {
		t.Fatalf("commit: %v %v", ok, err)
	}
	if err := r.Merge(ctx, branch, "merge t1"); err != nil {
		t.Fatal(err)
	}
	r.RemoveWorktree(ctx, wt)
	r.Close(ctx)

	if got := sh(t, dir, "show", "relay/run1/integration:f.txt"); got != "x" {
		t.Fatalf("integration f.txt = %q", got)
	}
	if st := sh(t, dir, "status", "--porcelain"); st != "" {
		t.Fatalf(".relay should be excluded from status, got %q", st)
	}
	if wl := sh(t, dir, "worktree", "list"); strings.Contains(wl, ".relay") {
		t.Fatalf("worktrees left: %s", wl)
	}
	// Opening again must not duplicate the exclude line.
	r2, err := Open(ctx, dir, "run2")
	if err != nil {
		t.Fatal(err)
	}
	r2.Close(ctx)
	ex, _ := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if strings.Count(string(ex), ".relay/") != 1 {
		t.Fatalf("exclude file:\n%s", ex)
	}
}

func TestMergeConflictAborts(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	r, _ := Open(ctx, dir, "c")
	defer r.Close(ctx)
	a, ab, _ := r.NewTask(ctx, "a")
	b, bb, _ := r.NewTask(ctx, "b")
	os.WriteFile(filepath.Join(a, "same.txt"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(b, "same.txt"), []byte("b\n"), 0o644)
	Commit(ctx, a, "a")
	Commit(ctx, b, "b")
	if err := r.Merge(ctx, ab, "a"); err != nil {
		t.Fatal(err)
	}
	if err := r.Merge(ctx, bb, "b"); err == nil || !strings.Contains(err.Error(), "merge conflict") {
		t.Fatalf("want conflict, got %v", err)
	}
	// Integration must be left clean and mergeable after the abort.
	if st := sh(t, r.IntegDir, "status", "--porcelain"); st != "" {
		t.Fatalf("integration left mid-merge: %q", st)
	}
}

func TestOpenRejectsNonRepo(t *testing.T) {
	if _, err := Open(context.Background(), t.TempDir(), "x"); err == nil {
		t.Fatal("want error outside a git repo")
	}
}

func TestChangedSeesModifiedNewAndRenamed(t *testing.T) {
	dir := repo(t)
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "old.go"), []byte("package a\n"), 0o644)
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-q", "-m", "files")
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n// edit\n"), 0o644) // modified, unstaged
	os.MkdirAll(filepath.Join(dir, "sub dir"), 0o755)
	os.WriteFile(filepath.Join(dir, "sub dir", "new.go"), []byte("package b\n"), 0o644) // untracked, space in path
	sh(t, dir, "mv", "old.go", "renamed.go")                                            // staged rename
	got, err := Changed(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"a.go", "renamed.go", "sub dir/new.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
}
