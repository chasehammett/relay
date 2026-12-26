package config

import (
	"path/filepath"
	"testing"
)

// Every shipped example config loads, validates, and has a lint-clean
// blueprint, so a copy-paste starting point never starts with a warning.
func TestExampleConfigsAreValid(t *testing.T) {
	paths, _ := filepath.Glob("../../examples/configs/*.json")
	demo, _ := filepath.Glob("../../examples/factory-demo/*.json")
	paths = append(paths, demo...)
	if len(paths) < 5 {
		t.Fatalf("found only %d example configs", len(paths))
	}
	for _, p := range paths {
		cfg, err := Load(p)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if cfg.Factory != nil {
			if lint := cfg.Factory.Lint(); len(lint) > 0 {
				t.Errorf("%s: %q", p, lint)
			}
		}
	}
}
