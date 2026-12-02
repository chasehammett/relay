package main

// relay mcp: serve relay to other agents over the Model Context Protocol.
//
// Claude Code (or any MCP client) can then plan, start and watch relay runs:
//
//	claude mcp add relay -- relay mcp -C /path/to/repo
//
// The repository and config are fixed when the server starts, so a client
// can only run relay where the user pointed it. Runs are long, so relay_run
// starts one in the background and returns its ID; relay_status reads the
// run's checkpoint. One run at a time: a run owns the repository's worktrees.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/chasehammett/relay/internal/pipeline"
)

func cmdMCP(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dir := fs.String("C", ".", "repository the server works in")
	cfgPath := fs.String("c", "", "config file (default: relay.json in the repository)")
	_ = fs.Parse(args)
	return newMCPServer(ctx, *dir, *cfgPath).Run(ctx, &mcp.StdioTransport{})
}

// mcpRelay holds the server's state: where it works and the run in flight.
type mcpRelay struct {
	ctx     context.Context // outlives each tool call, so background runs keep going
	dir     string
	cfgPath string

	mu      sync.Mutex
	running string // run ID, empty when idle
	done    chan struct{}
	lastErr map[string]string
}

type goalInput struct {
	Goal string `json:"goal" jsonschema:"what relay should accomplish in the repository"`
}

type runIDInput struct {
	RunID string `json:"run_id,omitempty" jsonschema:"run to report on; empty lists all runs"`
}

type runStarted struct {
	RunID string `json:"run_id"`
	Note  string `json:"note"`
}

type runStatus struct {
	RunID   string           `json:"run_id,omitempty"`
	Running bool             `json:"running"`
	Error   string           `json:"error,omitempty"`
	Report  *pipeline.Report `json:"report,omitempty"`
	Runs    []runListEntry   `json:"runs,omitempty"`
}

type runListEntry struct {
	RunID   string `json:"run_id"`
	Running bool   `json:"running"`
	Passed  bool   `json:"passed"`
	Goal    string `json:"goal"`
}

func newMCPServer(ctx context.Context, dir, cfgPath string) *mcp.Server {
	if cfgPath == "" {
		cfgPath = filepath.Join(dir, "relay.json")
	}
	r := &mcpRelay{ctx: ctx, dir: dir, cfgPath: cfgPath, lastErr: map[string]string{}}
	s := mcp.NewServer(&mcp.Implementation{Name: "relay", Version: buildVersion()}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "relay_plan",
		Description: "Ask relay's planner to break a goal into tasks, without running them. Returns the plan."}, r.plan)
	mcp.AddTool(s, &mcp.Tool{Name: "relay_run",
		Description: "Start a relay run (plan, parallel workers, gates, verifier) in the background. Returns the run ID; poll relay_status."}, r.run)
	mcp.AddTool(s, &mcp.Tool{Name: "relay_status",
		Description: "Report on a relay run: whether it is still running, its tasks, gates, verdict and cost. With no run_id, list runs."}, r.status)
	return s
}

func (r *mcpRelay) busy() error {
	if r.running != "" {
		return fmt.Errorf("run %s is still in progress; one run at a time", r.running)
	}
	return nil
}

func (r *mcpRelay) plan(ctx context.Context, _ *mcp.CallToolRequest, in goalInput) (*mcp.CallToolResult, *pipeline.Plan, error) {
	if in.Goal == "" {
		return nil, nil, errors.New("goal is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.busy(); err != nil {
		return nil, nil, err
	}
	p, err := newPipeline(ctx, r.cfgPath)
	if err != nil {
		return nil, nil, err
	}
	run, err := openRun(ctx, p, r.dir)
	if err != nil {
		return nil, nil, err
	}
	defer run.close()
	plan, err := p.PlanOnly(ctx, in.Goal)
	if err != nil {
		return nil, nil, err
	}
	return nil, &plan, nil
}

func (r *mcpRelay) run(_ context.Context, _ *mcp.CallToolRequest, in goalInput) (*mcp.CallToolResult, runStarted, error) {
	if in.Goal == "" {
		return nil, runStarted{}, errors.New("goal is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.busy(); err != nil {
		return nil, runStarted{}, err
	}
	p, err := newPipeline(r.ctx, r.cfgPath)
	if err != nil {
		return nil, runStarted{}, err
	}
	files, err := openRun(r.ctx, p, r.dir)
	if err != nil {
		return nil, runStarted{}, err
	}
	id := p.Repo.RunID
	r.running, r.done = id, make(chan struct{})
	go func() {
		_, runErr := p.Run(r.ctx, in.Goal)
		files.close()
		r.mu.Lock()
		defer r.mu.Unlock()
		if runErr != nil {
			r.lastErr[id] = runErr.Error()
		}
		r.running = ""
		close(r.done)
	}()
	return nil, runStarted{RunID: id, Note: "started; call relay_status with this run_id to follow it"}, nil
}

func (r *mcpRelay) status(_ context.Context, _ *mcp.CallToolRequest, in runIDInput) (*mcp.CallToolResult, runStatus, error) {
	r.mu.Lock()
	running, errs := r.running, map[string]string{}
	for k, v := range r.lastErr {
		errs[k] = v
	}
	r.mu.Unlock()
	runsDir, err := runsRoot(r.dir)
	if err != nil {
		return nil, runStatus{}, err
	}
	if in.RunID == "" {
		var out runStatus
		entries, _ := os.ReadDir(runsDir)
		for _, e := range entries {
			rep, err := readReport(filepath.Join(runsDir, e.Name()))
			if err != nil && e.Name() != running {
				continue
			}
			le := runListEntry{RunID: e.Name(), Running: e.Name() == running}
			if rep != nil {
				le.Passed, le.Goal = rep.Passed, rep.Goal
			}
			out.Runs = append(out.Runs, le)
		}
		sort.Slice(out.Runs, func(i, j int) bool { return out.Runs[i].RunID > out.Runs[j].RunID })
		return nil, out, nil
	}
	if filepath.Base(in.RunID) != in.RunID {
		return nil, runStatus{}, fmt.Errorf("invalid run_id %q", in.RunID)
	}
	out := runStatus{RunID: in.RunID, Running: in.RunID == running, Error: errs[in.RunID]}
	rep, err := readReport(filepath.Join(runsDir, in.RunID))
	if err != nil && !out.Running {
		return nil, runStatus{}, fmt.Errorf("no run %s", in.RunID)
	}
	out.Report = rep
	return nil, out, nil
}

// runsRoot is where relay keeps runs: .relay/runs at the repository root,
// which is not dir itself when the server was started in a subdirectory.
func runsRoot(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git repository", dir)
	}
	return filepath.Join(strings.TrimSpace(string(out)), ".relay", "runs"), nil
}

func readReport(runDir string) (*pipeline.Report, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "report.json"))
	if err != nil {
		return nil, err
	}
	var rep pipeline.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return nil, err
	}
	return &rep, nil
}
