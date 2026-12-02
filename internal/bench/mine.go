package bench

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
)

// MineOptions controls task extraction from a repository's history.
type MineOptions struct {
	Repo  string // local repository path
	Since string // only commits after this date (git --since syntax); set it past your models' training cutoff
	Until string
	Max   int // stop after this many accepted instances; 0 = no limit
	// Runs is how many times the pre- and post-fix test states are run.
	// A test must behave identically in every run to be used. Default 2.
	Runs int
	// Statement picks the task text: "subject" (default) uses only the commit
	// subject, because commit bodies often describe the fix itself.
	// "message" uses the full message. Statements, if set, overrides per commit
	// (e.g. with the linked issue's text) and is recorded as source "file".
	Statement  string
	Statements map[string]string
	TestCmd    []string
	Parser     string
	Timeout    time.Duration
	Log        io.Writer
}

// Rejection records why a candidate commit was not turned into a task, so
// the dataset can be audited.
type Rejection struct {
	Commit string `json:"commit"`
	Reason string `json:"reason"`
}

func (o *MineOptions) logf(format string, args ...any) {
	if o.Log != nil {
		fmt.Fprintf(o.Log, format+"\n", args...)
	}
}

// Mine walks the repository's non-merge commits oldest-first and returns one
// validated instance per commit that changes both code and tests, whose new
// tests fail before the fix and pass after it. Every accepted instance has
// been graded with its gold patch (must resolve) and an empty patch (must not).
func Mine(ctx context.Context, o MineOptions) ([]Instance, []Rejection, error) {
	if o.Runs <= 0 {
		o.Runs = 2
	}
	if o.Parser == "" {
		o.Parser = ParserGoTest
	}
	if len(o.TestCmd) == 0 {
		o.TestCmd = DefaultGoTestCmd
	}
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return nil, nil, err
	}
	args := []string{"rev-list", "--no-merges", "--reverse", "--format=%H %P"}
	if o.Since != "" {
		args = append(args, "--since="+o.Since)
	}
	if o.Until != "" {
		args = append(args, "--until="+o.Until)
	}
	out, err := git(ctx, repo, append(args, "HEAD")...)
	if err != nil {
		return nil, nil, err
	}

	var insts []Instance
	var rejects []Rejection
	reject := func(c, why string) {
		rejects = append(rejects, Rejection{Commit: c, Reason: why})
		o.logf("  skip %s: %s", short(c), why)
	}
	for _, line := range strings.Split(out, "\n") {
		if o.Max > 0 && len(insts) >= o.Max {
			break
		}
		if strings.HasPrefix(line, "commit ") || strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 { // root commit or unexpected format
			continue
		}
		commit, parent := f[0], f[1]
		if err := ctx.Err(); err != nil {
			return insts, rejects, err
		}
		inst, why, err := o.candidate(ctx, repo, commit, parent)
		if err != nil {
			return insts, rejects, err
		}
		if why != "" {
			reject(commit, why)
			continue
		}
		o.logf("  task %s: %d FAIL_TO_PASS, %d PASS_TO_PASS", inst.InstanceID, len(inst.FailToPass), len(inst.PassToPass))
		insts = append(insts, *inst)
	}
	return insts, rejects, nil
}

// candidate returns an instance, or a non-empty reason it was rejected.
func (o *MineOptions) candidate(ctx context.Context, repo, commit, parent string) (*Instance, string, error) {
	files, err := ChangedFiles(ctx, repo, parent, commit)
	if err != nil {
		return nil, "", err
	}
	var tests, src []string
	for _, f := range files {
		if IsTestFile(f) {
			tests = append(tests, f)
		} else {
			src = append(src, f)
		}
	}
	if len(tests) == 0 {
		return nil, "no test changes", nil
	}
	if !hasCode(src, o.Parser) {
		return nil, "no code changes", nil
	}
	testPatch, err := DiffPaths(ctx, repo, parent, commit, tests)
	if err != nil {
		return nil, "", err
	}
	gold, err := DiffPaths(ctx, repo, parent, commit, src)
	if err != nil {
		return nil, "", err
	}
	o.logf("candidate %s: %d code file(s), %d test file(s)", short(commit), len(src), len(tests))

	base, err := o.runAt(ctx, repo, parent, "", 1)
	if err != nil {
		return nil, "", err
	}
	pre, err := o.runAt(ctx, repo, parent, testPatch, o.Runs)
	if err != nil {
		return nil, "", err
	}
	if pre == nil {
		return nil, "hidden tests do not apply to the parent commit", nil
	}
	post, err := o.runAt(ctx, repo, commit, "", o.Runs)
	if err != nil {
		return nil, "", err
	}
	f2p, p2p, flaky := Classify(base[0], pre, post)
	if len(flaky) > 0 {
		o.logf("  dropped %d flaky test(s)", len(flaky))
	}
	if len(f2p) == 0 {
		return nil, "no test fails before the fix and passes after it", nil
	}

	msg, err := git(ctx, repo, "log", "-1", "--format=%B", commit)
	if err != nil {
		return nil, "", err
	}
	date, _ := git(ctx, repo, "log", "-1", "--format=%cI", commit)
	stmt, source := statement(msg, o.Statement), o.statementMode()
	if s, ok := o.Statements[commit]; ok {
		stmt, source = s, "file"
	} else if s, ok := o.Statements[short(commit)]; ok {
		stmt, source = s, "file"
	}
	inst := &Instance{
		InstanceID:       filepath.Base(repo) + "-" + short(commit),
		Repo:             repo,
		BaseCommit:       parent,
		Patch:            gold,
		TestPatch:        testPatch,
		ProblemStatement: stmt,
		FailToPass:       f2p,
		PassToPass:       p2p,
		CreatedAt:        strings.TrimSpace(date),
		FixCommit:        commit,
		StatementSource:  source,
		TestCmd:          o.TestCmd,
		Parser:           o.Parser,
	}

	// Validate the instance through the same grading path solvers face.
	if g := Grade(ctx, inst, gold, o.Timeout); !g.Resolved {
		return nil, fmt.Sprintf("gold patch does not resolve its own task (%s)", g.Status), nil
	}
	if g := Grade(ctx, inst, "", o.Timeout); g.Resolved {
		return nil, "an empty patch already resolves the task", nil
	}
	return inst, "", nil
}

// runAt runs the test command n times at commit (+ optional patch). It
// returns nil results if the patch does not apply.
func (o *MineOptions) runAt(ctx context.Context, repo, commit, patch string, n int) ([]map[string]Status, error) {
	co, err := NewCheckout(ctx, repo, commit)
	if err != nil {
		return nil, err
	}
	defer co.Close()
	if err := ApplyPatch(ctx, co.Dir, patch); err != nil {
		return nil, nil
	}
	var runs []map[string]Status
	for i := 0; i < n; i++ {
		r, err := RunTests(ctx, co.Dir, o.TestCmd, o.Parser, o.Timeout)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r.Results)
	}
	return runs, nil
}

func hasCode(files []string, parser string) bool {
	for _, f := range files {
		if parser != ParserGoTest || strings.HasSuffix(f, ".go") {
			return true
		}
	}
	return false
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}
