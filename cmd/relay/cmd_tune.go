package main

// relay tune: routing advice from eval results.

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/eval"
	"github.com/chasehammett/relay/internal/tune"
)

func cmdTune(args []string) error {
	fs := flag.NewFlagSet("tune", flag.ExitOnError)
	results := fs.String("results", "results.jsonl", "results file from relay eval, with solo baselines")
	minPairs := fs.Int("min-pairs", 20, "paired instances a comparison needs before advice is settled")
	cfgPath := fs.String("c", "", "config to apply the advice to (optional)")
	out := fs.String("o", "", "where to write the tuned config (default: print it)")
	_ = fs.Parse(args)
	recs, err := eval.ReadJSONL[eval.Record](*results)
	if err != nil {
		return err
	}
	s, err := tune.Suggest(recs, *minPairs)
	if err != nil {
		return err
	}
	fmt.Fprint(os.Stderr, tune.Format(s))
	if *cfgPath == "" {
		return nil
	}
	raw, err := os.ReadFile(*cfgPath)
	if err != nil {
		return err
	}
	tuned, err := tune.Apply(raw, s)
	if err != nil {
		return err
	}
	// The result must load like any hand-written config, from the same
	// directory so relative agent paths resolve the same way.
	check, err := os.CreateTemp(dirOf(*cfgPath), ".relay-tune-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(check.Name()) }()
	if _, err := check.Write(tuned); err != nil {
		return err
	}
	_ = check.Close()
	if _, err := config.Load(check.Name()); err != nil {
		return fmt.Errorf("tuned config would not load: %w", err)
	}
	if *out == "" {
		fmt.Print(string(tuned))
		return nil
	}
	if err := os.WriteFile(*out, tuned, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s; review it, then run with -c %s\n", *out, *out)
	return nil
}

func dirOf(path string) string {
	if d := filepath.Dir(path); d != "" {
		return d
	}
	return "."
}
