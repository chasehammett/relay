// Unified-diff plumbing: applying, extracting, and splitting patches by file.

package bench

import (
	"context"
	"os"
	"sort"
	"strings"
)

// ApplyPatch applies a unified diff. It tries a strict apply, then a
// recount for hunks whose line counts drifted. Empty patches are a no-op.
func ApplyPatch(ctx context.Context, dir, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	f, err := os.CreateTemp("", "relay-*.diff")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	if _, err := f.WriteString(patch); err != nil {
		f.Close()
		return err
	}
	f.Close()
	var lastErr error
	for _, args := range [][]string{
		{"apply", "--whitespace=nowarn", f.Name()},
		{"apply", "--whitespace=nowarn", "--recount", f.Name()},
	} {
		if _, lastErr = git(ctx, dir, args...); lastErr == nil {
			return nil
		}
	}
	return lastErr
}

// WorkingDiff returns everything that differs from base in dir: committed,
// staged, unstaged and untracked. This is the solver's patch.
func WorkingDiff(ctx context.Context, dir, base string) (string, error) {
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return "", err
	}
	return git(ctx, dir, "diff", "--cached", "--binary", base)
}

// ChangedFiles lists paths changed between two commits.
func ChangedFiles(ctx context.Context, repo, from, to string) ([]string, error) {
	out, err := git(ctx, repo, "diff", "--name-only", "--no-renames", from, to)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			files = append(files, l)
		}
	}
	sort.Strings(files)
	return files, nil
}

// DiffPaths is the diff between two commits restricted to paths.
func DiffPaths(ctx context.Context, repo, from, to string, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	args := append([]string{"diff", "--binary", "--no-renames", from, to, "--"}, paths...)
	return git(ctx, repo, args...)
}

// FilePatch is one file's section of a unified diff.
type FilePatch struct {
	Path string
	Text string
}

// SplitPatch cuts a git diff into per-file sections.
func SplitPatch(patch string) []FilePatch {
	var out []FilePatch
	var cur *FilePatch
	for _, line := range strings.SplitAfter(patch, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			if cur != nil {
				out = append(out, *cur)
			}
			cur = &FilePatch{Path: pathFromHeader(line)}
		}
		if cur != nil {
			cur.Text += line
		}
	}
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// pathFromHeader reads "diff --git a/x b/x" and returns x (the b side).
func pathFromHeader(h string) string {
	h = strings.TrimSpace(strings.TrimPrefix(h, "diff --git "))
	if i := strings.LastIndex(h, " b/"); i >= 0 {
		return h[i+3:]
	}
	return h
}

// FilterHiddenTests removes the solver's edits to any file the hidden test
// patch touches. The hidden tests are the referee; a solver may not rewrite
// them. Edits to other test files are kept, so deleting or weakening an
// existing test shows up as a PASS_TO_PASS failure.
func FilterHiddenTests(modelPatch, testPatch string) (kept string, dropped []string) {
	hidden := map[string]bool{}
	for _, fp := range SplitPatch(testPatch) {
		hidden[fp.Path] = true
	}
	var b strings.Builder
	for _, fp := range SplitPatch(modelPatch) {
		if hidden[fp.Path] {
			dropped = append(dropped, fp.Path)
			continue
		}
		b.WriteString(fp.Text)
	}
	return b.String(), dropped
}
