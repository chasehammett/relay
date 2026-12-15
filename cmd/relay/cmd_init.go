package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/models"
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
	if err := os.WriteFile(*cfgPath, []byte(config.Sample), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s. Enable Ergo in the Bedrock console, edit gates for your project, then run relay doctor.\n", *cfgPath)
	return nil
}

// initFactory adds the default blueprint to a config, creating the starter
// config first if there is none. Its stations use the worker role for cheap
// work and the verifier role for reviews.
func initFactory(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = []byte(config.Sample), nil
	}
	if err != nil {
		return err
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, ok := raw["factory"]; ok {
		return fmt.Errorf("%s already has a factory blueprint", path)
	}
	var roles config.Roles
	_ = json.Unmarshal(raw["roles"], &roles)
	if roles.Worker == "" || roles.Verifier == "" {
		return fmt.Errorf("%s needs roles.worker and roles.verifier for the default blueprint", path)
	}
	raw["factory"], _ = json.Marshal(factory.DefaultBlueprint(roles.Worker, roles.Verifier))
	out, err := models.MarshalConfig(raw)
	if err != nil {
		return err
	}
	if _, err := config.Parse(out, filepath.Dir(path)); err != nil {
		return err
	}
	if err := models.WriteFileAtomic(path, out); err != nil {
		return err
	}
	fmt.Printf("wrote %s with the default blueprint: office-hours, spec, plan-review, approve-plan, build, review, qa, ship.\nNext: relay serve, and open the panel.\n", path)
	return nil
}
