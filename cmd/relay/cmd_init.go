package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chasehammett/relay/internal/panel"
)

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file to create")
	withFactory := fs.Bool("factory", false, "include the default factory blueprint (zstack stations); adds it to an existing config")
	_ = fs.Parse(args)
	if *withFactory {
		return initFactory(*cfgPath)
	}
	if _, err := os.Stat(*cfgPath); err == nil {
		return fmt.Errorf("%s already exists", *cfgPath)
	}
	b, err := panel.Starter(filepath.Dir(*cfgPath))
	if err != nil {
		return err
	}
	if err := os.WriteFile(*cfgPath, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s. It is set up for Amazon Bedrock; edit agents to use another provider. Check the gates fit your project, then run relay doctor.\n", *cfgPath)
	return nil
}

// initFactory adds the default blueprint to a config, creating the starter
// config first if there is none.
func initFactory(path string) error {
	if err := panel.InitFactory(path); err != nil {
		return err
	}
	fmt.Printf("wrote %s with the default blueprint: office-hours, spec, plan-review, approve-plan, build, review, qa, ship.\nNext: relay serve, and open the panel.\n", path)
	return nil
}
