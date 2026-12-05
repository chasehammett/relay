package main

// relay resume: continue an interrupted run from its last checkpoint.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/chasehammett/relay/internal/pipeline"
	"github.com/chasehammett/relay/internal/workspace"
)

func cmdResume(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("resume", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file (default: the one the run used)")
	dir := fs.String("C", ".", "repository the run was in")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: relay resume [-c relay.json] [-C dir] <run-id>")
	}
	runID := fs.Arg(0)

	root, err := exec.CommandContext(ctx, "git", "-C", *dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("%s is not a git repository", *dir)
	}
	reportPath := filepath.Join(strings.TrimSpace(string(root)), ".relay", "runs", runID, "report.json")
	b, err := os.ReadFile(reportPath)
	if err != nil {
		return fmt.Errorf("no checkpoint for run %s: %w", runID, err)
	}
	var rep pipeline.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return fmt.Errorf("%s: %w", reportPath, err)
	}
	if rep.Passed {
		return fmt.Errorf("run %s already passed; nothing to resume", runID)
	}

	explicit := false
	fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "c" })
	if !explicit && rep.Config != "" {
		*cfgPath = rep.Config
	}
	p, err := newPipeline(ctx, *cfgPath)
	if err != nil {
		return err
	}
	repo, err := workspace.Reopen(ctx, *dir, runID, rep.Base)
	if err != nil {
		return err
	}
	run, err := attachRun(ctx, p, repo)
	if err != nil {
		return err
	}
	defer run.close()
	out, runErr := p.Resume(ctx, &rep)
	return finishRun(ctx, p, out, runErr)
}
