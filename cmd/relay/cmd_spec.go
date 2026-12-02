package main

// relay spec: export the pipeline as an Oracle Open Agent Specification flow.

import (
	"flag"
	"fmt"
	"os"

	"github.com/chasehammett/relay/internal/agentspec"
	"github.com/chasehammett/relay/internal/config"
)

func cmdSpec(args []string) error {
	fs := flag.NewFlagSet("spec", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	out := fs.String("out", "", "write to this file instead of stdout")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	doc, err := agentspec.Export(cfg)
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = fmt.Println(string(doc))
		return err
	}
	return os.WriteFile(*out, append(doc, '\n'), 0o644)
}
