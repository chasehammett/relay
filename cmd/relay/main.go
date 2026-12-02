// Command relay runs a planner -> workers -> verifier coding pipeline over any
// mix of coding agents.
//
//	relay init                      write a starter relay.json
//	relay plan "goal"               print the plan only
//	relay run  "goal"               plan, implement, verify
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/pipeline"
	"github.com/chasehammett/relay/internal/workspace"
)

const usage = `relay: planner -> workers -> verifier for coding agents

usage:
  relay init [-c relay.json]
  relay plan [-c relay.json] [-C dir] [-goal-file f] "goal"
  relay run  [-c relay.json] [-C dir] [-goal-file f] "goal"

relay never touches your checked-out branch. Results land on
relay/<run-id>/integration; review and merge it yourself.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "init":
		err = cmdInit(os.Args[2:])
	case "plan", "run":
		err = cmdRun(ctx, os.Args[1], os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", os.Args[1], usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file to create")
	_ = fs.Parse(args)
	if _, err := os.Stat(*cfgPath); err == nil {
		return fmt.Errorf("%s already exists", *cfgPath)
	}
	if err := os.WriteFile(*cfgPath, []byte(config.Sample), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s. Set the Ergo model_id from the Bedrock console and edit gates for your project.\n", *cfgPath)
	return nil
}

func cmdRun(ctx context.Context, mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository to work in")
	goalFile := fs.String("goal-file", "", "read the goal from a file")
	_ = fs.Parse(args)

	goal := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *goalFile != "" {
		b, err := os.ReadFile(*goalFile)
		if err != nil {
			return err
		}
		goal = strings.TrimSpace(string(b))
	}
	if goal == "" {
		return errors.New("a goal is required")
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	agents := map[string]agent.Agent{}
	get := func(name string) (agent.Agent, error) {
		if name == "" {
			return nil, nil
		}
		if a, ok := agents[name]; ok {
			return a, nil
		}
		a, err := config.Build(ctx, name, cfg.Agents[name])
		agents[name] = a
		return a, err
	}
	p := &pipeline.Pipeline{Cfg: cfg, Log: os.Stderr}
	if p.Planner, err = get(cfg.Roles.Planner); err != nil {
		return err
	}
	if p.Worker, err = get(cfg.Roles.Worker); err != nil {
		return err
	}
	if p.Escalation, err = get(cfg.Roles.Escalation); err != nil {
		return err
	}
	if p.Verifier, err = get(cfg.Roles.Verifier); err != nil {
		return err
	}

	runID := newRunID()
	repo, err := workspace.Open(ctx, *dir, runID)
	if err != nil {
		return err
	}
	defer repo.Close(context.Background())
	p.Repo = repo
	if err := os.MkdirAll(repo.RunDir(), 0o755); err != nil {
		return err
	}
	led, err := ledger.Open(filepath.Join(repo.RunDir(), "ledger.jsonl"))
	if err != nil {
		return err
	}
	defer led.Close()
	p.Ledger = led

	if mode == "plan" {
		plan, err := p.PlanOnly(ctx, goal)
		if err != nil {
			return err
		}
		out, _ := json.MarshalIndent(plan, "", "  ")
		fmt.Println(string(out))
		return nil
	}

	fmt.Fprintf(os.Stderr, "relay run %s from %s\n", runID, repo.Base[:12])
	rep, runErr := p.Run(ctx, goal)
	if rep != nil {
		b, _ := json.MarshalIndent(rep, "", "  ")
		_ = os.WriteFile(filepath.Join(repo.RunDir(), "report.json"), b, 0o644)
		printSummary(ctx, repo, rep, led)
	}
	if runErr != nil {
		return runErr
	}
	if !rep.Passed {
		return errors.New("verification did not pass; see report.json and the integration branch")
	}
	return nil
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
	fmt.Printf("details: %s\n", repo.RunDir())
}
