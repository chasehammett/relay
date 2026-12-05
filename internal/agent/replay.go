package agent

// Record and replay. Recorder wraps any agent and saves every call's result
// together with the change the call made to its working directory, as a git
// patch. Replay plays a recording back: same outputs, same costs, same errors,
// and the same file changes, applied with git. A real run recorded once
// becomes a regression test that runs offline, for free, in seconds.
//
// Calls are matched by agent, role, task and how many times that agent has
// been called for that role and task, not by global order: parallel workers
// finish in a different order every run, but each task's sequence of calls
// is deterministic.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Recording is one recorded call.
type Recording struct {
	Agent        string  `json:"agent"`
	Role         string  `json:"role"`
	Task         string  `json:"task,omitempty"`
	Seq          int     `json:"seq"` // 1 for the first call with this agent, role and task
	PromptSHA256 string  `json:"prompt_sha256"`
	Output       string  `json:"output"`
	Error        string  `json:"error,omitempty"`
	Transport    bool    `json:"transport,omitempty"` // the error was a transport failure
	DurationMS   int64   `json:"duration_ms"`
	InputTokens  int64   `json:"input_tokens,omitempty"`
	OutputTokens int64   `json:"output_tokens,omitempty"`
	CostUSD      float64 `json:"cost_usd,omitempty"`
	Patch        string  `json:"patch,omitempty"` // git diff --binary of what the call changed
}

func callKey(agent, role, task string) string { return agent + "\x00" + role + "\x00" + task }

// FixtureFile is a recording shared by every agent of a run.
type FixtureFile struct {
	mu   sync.Mutex
	f    *os.File
	seq  map[string]int
	recs map[string][]Recording // for replay
	used map[string]int
}

// CreateFixture opens path for recording (appending).
func CreateFixture(path string) (*FixtureFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	return &FixtureFile{f: f, seq: map[string]int{}}, nil
}

// OpenFixture loads a recording for replay.
func OpenFixture(path string) (*FixtureFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fx := &FixtureFile{recs: map[string][]Recording{}, used: map[string]int{}}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var r Recording
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		k := callKey(r.Agent, r.Role, r.Task)
		fx.recs[k] = append(fx.recs[k], r)
	}
	return fx, sc.Err()
}

// Close finishes a recording.
func (fx *FixtureFile) Close() error {
	if fx.f == nil {
		return nil
	}
	return fx.f.Close()
}

// Recorder wraps an agent and records every call to the fixture.
type Recorder struct {
	Agent
	Fixture *FixtureFile
}

func (r Recorder) Run(ctx context.Context, req Request) (Result, error) {
	before := treeOf(ctx, req.Dir)
	res, err := r.Agent.Run(ctx, req)
	rec := Recording{Agent: r.Name(), Role: req.Role, Task: req.Task, PromptSHA256: digest(req.Prompt),
		Output: res.Output, DurationMS: res.Duration.Milliseconds(), InputTokens: res.InputTokens,
		OutputTokens: res.OutputTokens, CostUSD: res.CostUSD}
	if err != nil {
		rec.Error, rec.Transport = err.Error(), Transport(err)
	}
	if before != "" {
		if after := treeOf(ctx, req.Dir); after != "" && after != before {
			rec.Patch, _ = gitOut(ctx, req.Dir, nil, "diff", "--binary", before, after)
		}
	}
	r.Fixture.mu.Lock()
	defer r.Fixture.mu.Unlock()
	k := callKey(rec.Agent, rec.Role, rec.Task)
	r.Fixture.seq[k]++
	rec.Seq = r.Fixture.seq[k]
	b, jerr := json.Marshal(rec)
	if jerr == nil {
		_, jerr = r.Fixture.f.Write(append(b, '\n'))
	}
	if jerr != nil && err == nil {
		err = fmt.Errorf("recording %s: %w", r.Name(), jerr)
	}
	return res, err
}

// Provider and Model pass through, so traces still describe the model.
func (r Recorder) Provider() string {
	if d, ok := r.Agent.(Describer); ok {
		return d.Provider()
	}
	return ""
}
func (r Recorder) Model() string {
	if d, ok := r.Agent.(Describer); ok {
		return d.Model()
	}
	return ""
}

// Replay plays back the recorded calls of one agent.
type Replay struct {
	ID      string
	Fixture *FixtureFile
}

// ErrNotRecorded is a call the recording has no answer for: the run has
// diverged from the recorded one.
var ErrNotRecorded = errors.New("call not in the recording")

func (r Replay) Name() string { return r.ID }

func (r Replay) Run(ctx context.Context, req Request) (Result, error) {
	r.Fixture.mu.Lock()
	k := callKey(r.ID, req.Role, req.Task)
	n := r.Fixture.used[k]
	recs := r.Fixture.recs[k]
	if n >= len(recs) {
		r.Fixture.mu.Unlock()
		return Result{}, fmt.Errorf("agent %s: %w (role %s, task %q, call %d)", r.ID, ErrNotRecorded, req.Role, req.Task, n+1)
	}
	r.Fixture.used[k] = n + 1
	rec := recs[n]
	r.Fixture.mu.Unlock()

	if rec.Patch != "" {
		if _, err := gitOut(ctx, req.Dir, strings.NewReader(rec.Patch), "apply", "--binary", "--whitespace=nowarn", "-"); err != nil {
			return Result{}, fmt.Errorf("agent %s: replaying recorded change: %w", r.ID, err)
		}
	}
	res := Result{Output: rec.Output, Duration: time.Duration(rec.DurationMS) * time.Millisecond,
		InputTokens: rec.InputTokens, OutputTokens: rec.OutputTokens, CostUSD: rec.CostUSD}
	if rec.Error != "" {
		err := errors.New(rec.Error)
		if rec.Transport {
			err = fmt.Errorf("%s: %w", rec.Error, ErrUnavailable)
		}
		return res, err
	}
	return res, nil
}

// Unused lists recorded calls a replay never asked for, a sign the run took
// a different path from the recorded one.
func (fx *FixtureFile) Unused() []string {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	var out []string
	for k, recs := range fx.recs {
		if fx.used[k] < len(recs) {
			parts := strings.Split(k, "\x00")
			out = append(out, fmt.Sprintf("%s/%s/%s: %d of %d calls", parts[0], parts[1], parts[2], fx.used[k], len(recs)))
		}
	}
	return out
}

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// treeOf snapshots a git working directory as a tree object without touching
// its real index; "" if dir is not a git checkout.
func treeOf(ctx context.Context, dir string) string {
	if dir == "" {
		return ""
	}
	idx, err := os.CreateTemp("", "relay-index-*")
	if err != nil {
		return ""
	}
	_ = idx.Close()
	defer func() { _ = os.Remove(idx.Name()) }()
	env := []string{"GIT_INDEX_FILE=" + idx.Name()}
	_, _ = gitEnv(ctx, dir, env, "read-tree", "HEAD") // no HEAD yet: start empty
	if _, err := gitEnv(ctx, dir, env, "add", "-A", "."); err != nil {
		return ""
	}
	tree, err := gitEnv(ctx, dir, env, "write-tree")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(tree)
}

func gitOut(ctx context.Context, dir string, stdin *strings.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = stdin
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func gitEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	return string(out), err
}
