package main

// relay plan / relay run: execute the pipeline on a repository.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/pipeline"
	"github.com/chasehammett/relay/internal/telemetry"
	"github.com/chasehammett/relay/internal/workspace"
)

func cmdRun(ctx context.Context, mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository to work in")
	goalFile := fs.String("goal-file", "", "read the goal from a file")
	_ = fs.Parse(args)

	goal, err := readGoal(fs.Args(), *goalFile)
	if err != nil {
		return err
	}
	p, err := newPipeline(ctx, *cfgPath)
	if err != nil {
		return err
	}
	run, err := openRun(ctx, p, *dir)
	if err != nil {
		return err
	}
	defer run.close()

	if mode == "plan" {
		plan, err := p.PlanOnly(ctx, goal)
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(plan, "", "  ")
		fmt.Println(string(out))
		return nil
	}

	fmt.Fprintf(os.Stderr, "relay run %s from %s\n", p.Repo.RunID, p.Repo.Base[:12])
	rep, runErr := p.Run(ctx, goal)
	if rep != nil {
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(filepath.Join(p.Repo.RunDir(), "report.json"), b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "relay: writing report.json:", err)
		}
		printSummary(ctx, p.Repo, rep, p.Ledger)
	}
	if runErr != nil {
		return runErr
	}
	if !rep.Passed {
		return errors.New("verification did not pass; see report.json and the integration branch")
	}
	return nil
}

// readGoal takes the goal from the command line, or from a file.
func readGoal(args []string, file string) (string, error) {
	goal := strings.TrimSpace(strings.Join(args, " "))
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		goal = strings.TrimSpace(string(b))
	}
	if goal == "" {
		return "", errors.New("a goal is required")
	}
	return goal, nil
}

// newPipeline loads the config and builds every agent it names.
func newPipeline(ctx context.Context, cfgPath string) (*pipeline.Pipeline, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	roles, err := config.BuildRoles(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &pipeline.Pipeline{Cfg: cfg, Log: os.Stderr, Planner: roles.Planner, Worker: roles.Worker,
		Escalation: roles.Escalation, Verifier: roles.Verifier, Fallbacks: roles.Fallbacks,
		Pool: roles.Pool, Routes: roles.Routes}, nil
}

// runFiles owns what a run opens: the workspace, the ledger, the trace.
type runFiles struct {
	closers []func() error
}

// close releases everything in reverse order, reporting failures rather than
// hiding them: a ledger or trace that did not flush is worth knowing about.
func (r *runFiles) close() {
	for i := len(r.closers) - 1; i >= 0; i-- {
		if err := r.closers[i](); err != nil {
			fmt.Fprintln(os.Stderr, "relay:", err)
		}
	}
}

// openRun creates the run's workspace, ledger and trace file and attaches
// them to p. On error, anything already opened is released.
func openRun(ctx context.Context, p *pipeline.Pipeline, dir string) (*runFiles, error) {
	run := &runFiles{}
	fail := func(err error) (*runFiles, error) { run.close(); return nil, err }

	repo, err := workspace.Open(ctx, dir, newRunID())
	if err != nil {
		return nil, err
	}
	run.closers = append(run.closers, func() error { repo.Close(context.Background()); return nil })
	p.Repo = repo
	if err := os.MkdirAll(repo.RunDir(), 0o755); err != nil {
		return fail(err)
	}
	led, err := ledger.Open(filepath.Join(repo.RunDir(), "ledger.jsonl"))
	if err != nil {
		return fail(err)
	}
	run.closers = append(run.closers, led.Close)
	p.Ledger = led
	shutdown, err := telemetry.Setup(ctx, filepath.Join(repo.RunDir(), "trace.jsonl"))
	if err != nil {
		return fail(err)
	}
	run.closers = append(run.closers, func() error { return shutdown(context.Background()) })
	return run, nil
}

// newRunID is sortable by time and unique even for runs started in the same second.
func newRunID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func printSummary(ctx context.Context, repo *workspace.Repo, rep *pipeline.Report, led *ledger.Ledger) {
	fmt.Println()
	fmt.Printf("run %s: passed=%v gates=%v rounds=%d\n", rep.RunID, rep.Passed, rep.GatesPassed, rep.Rounds)
	if rep.Verdict.Summary != "" {
		fmt.Printf("verifier: %s\n", rep.Verdict.Summary)
	}
	for _, is := range rep.Verdict.Issues {
		fmt.Printf("  open issue: %s\n", is.Title)
	}
	fmt.Println("tasks:")
	for _, o := range rep.Outcomes {
		fmt.Printf("  r%d %-12s %-10s attempts=%d agent=%s\n", o.Round, o.Task.ID, o.Status, o.Attempts, o.Agent)
	}
	if stat, err := repo.DiffStat(ctx); err == nil && stat != "" {
		fmt.Println("changes:")
		for _, l := range strings.Split(stat, "\n") {
			fmt.Println("  " + strings.TrimSpace(l))
		}
	}
	fmt.Println("agents:")
	fmt.Print(led.Summary())
	fmt.Printf("\nreview:  git diff %s..%s\n", rep.Base[:12], rep.Integration)
	fmt.Printf("merge:   git merge %s\n", rep.Integration)
	fmt.Printf("details: %s (report.json, ledger.jsonl, trace.jsonl)\n", repo.RunDir())
}
