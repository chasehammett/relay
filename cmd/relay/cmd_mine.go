package main

// relay mine: turn a repository's history into graded task instances.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/chasehammett/relay/internal/eval"
)

func cmdMine(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mine", flag.ExitOnError)
	repo := fs.String("repo", ".", "local git repository to mine")
	since := fs.String("since", "", "only commits after this date; set it past your models' training cutoff")
	until := fs.String("until", "", "only commits before this date")
	max := fs.Int("max", 0, "stop after this many tasks (0 = no limit)")
	runs := fs.Int("runs", 2, "runs of each test state; tests must behave the same every run")
	stmt := fs.String("statement", "subject", "task text: subject (commit subject only) or message (full message, may describe the fix)")
	stmtFile := fs.String("statements", "", "JSON object mapping commit SHA to task text, e.g. the linked issue")
	testCmd := fs.String("test-cmd", strings.Join(eval.DefaultGoTestCmd, " "), "test command, split on spaces")
	parser := fs.String("parser", eval.ParserGoTest, "gotest (go test -json) or exit (whole command is one test)")
	out := fs.String("out", "tasks.jsonl", "output dataset")
	_ = fs.Parse(args)

	if *since == "" {
		fmt.Fprintln(os.Stderr, "warning: no -since. Commits from before a model's training cutoff may be memorised, which inflates scores.")
	}
	opts := eval.MineOptions{Repo: *repo, Since: *since, Until: *until, Max: *max, Runs: *runs,
		Statement: *stmt, TestCmd: strings.Fields(*testCmd), Parser: *parser, Log: os.Stderr}
	if *stmtFile != "" {
		b, err := os.ReadFile(*stmtFile)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &opts.Statements); err != nil {
			return fmt.Errorf("%s: %w", *stmtFile, err)
		}
	}

	insts, rejects, err := eval.Mine(ctx, opts)
	if werr := writeJSONL(*out, insts); werr != nil {
		return werr
	}
	if werr := writeJSONL(strings.TrimSuffix(*out, ".jsonl")+".rejected.jsonl", rejects); werr != nil {
		return werr
	}
	fmt.Fprintf(os.Stderr, "\n%d task(s) written to %s, %d commit(s) rejected (reasons in %s)\n",
		len(insts), *out, len(rejects), strings.TrimSuffix(*out, ".jsonl")+".rejected.jsonl")
	if err != nil {
		return err
	}
	if len(insts) == 0 {
		return errors.New("no tasks found; widen -since or check -test-cmd")
	}
	return nil
}

func writeJSONL[T any](path string, vs []T) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := eval.WriteJSONL(f, vs); err != nil {
		_ = f.Close() // the encode error is what matters
		return err
	}
	return f.Close()
}
