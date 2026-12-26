package main

// relay doctor: check everything a run needs, without spending tokens.

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/doctor"
)

func cmdDoctor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository to check")
	_ = fs.Parse(args)
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	checks := doctor.Run(ctx, cfg, *dir, doctor.DefaultEnv())
	fmt.Print(doctor.Format(checks))
	if doctor.Failed(checks) {
		return errors.New("doctor found problems; fix the FAIL lines above")
	}
	fmt.Println("\nno problems found (gate commands were looked up, not run)")
	return nil
}
