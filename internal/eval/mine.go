package eval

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
//
// For each commit the steps are: split it into fix and hidden tests, measure
// the tests in three states, build the instance, validate it by grading.
func Mine(ctx context.Context, o MineOptions) ([]Instance, []Rejection, error) {
	o.applyDefaults()
	repo, err := filepath.Abs(o.Repo)
	if err != nil {
		return nil, nil, err
	}
	commits, err := o.listCommits(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	var insts []Instance
	var rejects []Rejection
	for _, c := range commits {
		if o.Max > 0 && len(insts) >= o.Max {
			break
		}
		if err := ctx.Err(); err != nil {
			return insts, rejects, err
		}
		inst, why, err := o.mineCommit(ctx, c)
		if err != nil {
			return insts, rejects, err
		}
		if why != "" {
			rejects = append(rejects, Rejection{Commit: c.commit, Reason: why})
			o.logf("  skip %s: %s", short(c.commit), why)
			continue
		}
		o.logf("  task %s: %d FAIL_TO_PASS, %d PASS_TO_PASS", inst.InstanceID, len(inst.FailToPass), len(inst.PassToPass))
		insts = append(insts, *inst)
	}
	return insts, rejects, nil
}

func (o *MineOptions) applyDefaults() {
	if o.Runs <= 0 {
		o.Runs = 2
	}
	if o.Parser == "" {
		o.Parser = ParserGoTest
	}
	if len(o.TestCmd) == 0 {
		o.TestCmd = DefaultGoTestCmd
	}
}

// candidate is one commit split into the human fix and the hidden tests.
type candidate struct {
	repo, commit, parent string
	testPatch, gold      string
}

// listCommits returns non-merge commits with exactly one parent, oldest first.
func (o *MineOptions) listCommits(ctx context.Context, repo string) ([]candidate, error) {
	args := []string{"rev-list", "--no-merges", "--reverse", "--format=%H %P"}
	if o.Since != "" {
		args = append(args, "--since="+o.Since)
	}
	if o.Until != "" {
		args = append(args, "--until="+o.Until)
	}
	out, err := git(ctx, repo, append(args, "HEAD")...)
	if err != nil {
		return nil, err
	}
	var cs []candidate
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] != "commit" { // "<sha> <parent>"; root commits have no parent
			cs = append(cs, candidate{repo: repo, commit: f[0], parent: f[1]})
		}
	}
	return cs, nil
}

// mineCommit returns an instance, or a non-empty reason the commit was rejected.
func (o *MineOptions) mineCommit(ctx context.Context, c candidate) (*Instance, string, error) {
	if why, err := o.split(ctx, &c); why != "" || err != nil {
		return nil, why, err
	}
	f2p, p2p, why, err := o.measure(ctx, c)
	if why != "" || err != nil {
		return nil, why, err
	}
	inst, err := o.instance(ctx, c, f2p, p2p)
	if err != nil {
		return nil, "", err
	}
	return inst, o.validate(ctx, inst), nil
}

// split divides the commit's changes into the hidden test patch and the fix.
func (o *MineOptions) split(ctx context.Context, c *candidate) (string, error) {
	files, err := ChangedFiles(ctx, c.repo, c.parent, c.commit)
	if err != nil {
		return "", err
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
		return "no test changes", nil
	}
	if !hasCode(src, o.Parser) {
		return "no code changes", nil
	}
	if c.testPatch, err = DiffPaths(ctx, c.repo, c.parent, c.commit, tests); err != nil {
		return "", err
	}
	if c.gold, err = DiffPaths(ctx, c.repo, c.parent, c.commit, src); err != nil {
		return "", err
	}
	o.logf("candidate %s: %d code file(s), %d test file(s)", short(c.commit), len(src), len(tests))
	return "", nil
}

// measure runs the tests in the base, pre-fix and post-fix states and
// classifies them (see Classify).
func (o *MineOptions) measure(ctx context.Context, c candidate) (f2p, p2p []string, why string, err error) {
	base, err := o.runAt(ctx, c.repo, c.parent, "", 1)
	if err != nil {
		return nil, nil, "", err
	}
	pre, err := o.runAt(ctx, c.repo, c.parent, c.testPatch, o.Runs)
	if err != nil {
		return nil, nil, "", err
	}
	if pre == nil {
		return nil, nil, "hidden tests do not apply to the parent commit", nil
	}
	post, err := o.runAt(ctx, c.repo, c.commit, "", o.Runs)
	if err != nil {
		return nil, nil, "", err
	}
	f2p, p2p, flaky := Classify(base[0], pre, post)
	if len(flaky) > 0 {
		o.logf("  dropped %d flaky test(s)", len(flaky))
	}
	if len(f2p) == 0 {
		return nil, nil, "no test fails before the fix and passes after it", nil
	}
	return f2p, p2p, "", nil
}

func (o *MineOptions) instance(ctx context.Context, c candidate, f2p, p2p []string) (*Instance, error) {
	stmt, source, err := o.statementFor(ctx, c.repo, c.commit)
	if err != nil {
		return nil, err
	}
	date, _ := git(ctx, c.repo, "log", "-1", "--format=%cI", c.commit)
	return &Instance{
		InstanceID:       filepath.Base(c.repo) + "-" + short(c.commit),
		Repo:             c.repo,
		BaseCommit:       c.parent,
		Patch:            c.gold,
		TestPatch:        c.testPatch,
		ProblemStatement: stmt,
		FailToPass:       f2p,
		PassToPass:       p2p,
		CreatedAt:        strings.TrimSpace(date),
		FixCommit:        c.commit,
		StatementSource:  source,
		TestCmd:          o.TestCmd,
		Parser:           o.Parser,
	}, nil
}

// validate grades the instance through the same path solvers face: the human
// fix must resolve it and an empty patch must not. It returns a rejection
// reason, or "" if the instance is sound.
func (o *MineOptions) validate(ctx context.Context, inst *Instance) string {
	if g := Grade(ctx, inst, inst.Patch, o.Timeout); !g.Resolved {
		return fmt.Sprintf("gold patch does not resolve its own task (%s)", g.Status)
	}
	if g := Grade(ctx, inst, "", o.Timeout); g.Resolved {
		return "an empty patch already resolves the task"
	}
	return ""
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
