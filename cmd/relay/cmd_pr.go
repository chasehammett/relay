package main

// relay pr: push a run's integration branch and open a GitHub pull request.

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

	"github.com/chasehammett/relay/internal/github"
	"github.com/chasehammett/relay/internal/pipeline"
)

func cmdPR(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("pr", flag.ExitOnError)
	dir := fs.String("C", ".", "repository the run was in")
	remote := fs.String("remote", "origin", "git remote to push to")
	base := fs.String("base", "", "branch to merge into (default: the repository's default branch)")
	draft := fs.Bool("draft", false, "open as a draft even if the run passed")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: relay pr [-C dir] [-remote origin] [-base main] [-draft] <run-id>")
	}
	runID := fs.Arg(0)
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", *dir}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	root, err := git("rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(root, ".relay", "runs", runID, "report.json"))
	if err != nil {
		return fmt.Errorf("no report for run %s: %w", runID, err)
	}
	var rep pipeline.Report
	if err := json.Unmarshal(b, &rep); err != nil {
		return err
	}
	url, err := git("remote", "get-url", *remote)
	if err != nil {
		return err
	}
	owner, repo, err := github.ParseRemote(url)
	if err != nil {
		return err
	}
	client, err := github.NewClient(ctx)
	if err != nil {
		return err
	}
	if *base == "" {
		if *base, err = client.DefaultBranch(ctx, owner, repo); err != nil {
			return err
		}
	}
	head := "relay/" + runID
	if _, err := git("push", *remote, rep.Integration+":refs/heads/"+head); err != nil {
		return err
	}
	prURL, err := client.CreatePR(ctx, owner, repo, github.PullRequest{
		Title: github.Title(&rep), Head: head, Base: *base, Body: github.Body(&rep), Draft: *draft || !rep.Passed,
	})
	if err != nil {
		return err
	}
	fmt.Println(prURL)
	return nil
}
