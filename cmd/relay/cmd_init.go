package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/chasehammett/relay/internal/config"
)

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
	fmt.Printf("wrote %s. Enable Ergo in the Bedrock console, edit gates for your project, then run relay doctor.\n", *cfgPath)
	return nil
}
