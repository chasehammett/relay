package config

// Validation: one function per config section, run in a fixed order and over
// sorted names, so the same mistake always produces the same message.

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/chasehammett/relay/internal/agent"
)

// Validate reports the first problem in the config, or nil.
func (c *Config) Validate() error {
	for _, check := range []func() error{c.validateAgents, c.validateRoles, c.validateRouting, c.validateFallbacks, c.validateGates, c.validateFactory} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateAgents() error {
	for _, name := range sortedKeys(c.Agents) {
		a := c.Agents[name]
		switch a.Type {
		case "cli":
			if len(a.Command) == 0 {
				return fmt.Errorf("agent %s: cli agents need a command", name)
			}
			if a.Output != "" && a.Output != "text" && a.Output != agent.OutputClaudeJSON {
				return fmt.Errorf("agent %s: output %q is not text or %s", name, a.Output, agent.OutputClaudeJSON)
			}
		case "bedrock", "openai", "anthropic":
			if a.ModelID == "" {
				return fmt.Errorf("agent %s: %s agents need model_id", name, a.Type)
			}
			if err := validHarness(name, a); err != nil {
				return err
			}
		default:
			return fmt.Errorf("agent %s: unknown type %q (want cli, bedrock, openai or anthropic)", name, a.Type)
		}
	}
	return nil
}

func (c *Config) validateGates() error {
	for _, g := range c.Gates {
		if g.Scope != "" && g.Scope != "all" && g.Scope != ScopeChanged {
			return fmt.Errorf("gate %s: scope %q is not all or changed", g.Name, g.Scope)
		}
		if g.Scope == ScopeChanged && !strings.Contains(g.Run, "{packages}") && !strings.Contains(g.Run, "{files}") {
			return fmt.Errorf("gate %s: scope changed needs {packages} or {files} in run", g.Name)
		}
	}
	return nil
}

func (c *Config) validateRoles() error {
	required := []struct{ role, name string }{
		{"planner", c.Roles.Planner}, {"worker", c.Roles.Worker}, {"verifier", c.Roles.Verifier},
	}
	for _, r := range required {
		if r.name == "" {
			return fmt.Errorf("roles.%s is required", r.role)
		}
		if err := c.known("roles."+r.role+" refers to", r.name); err != nil {
			return err
		}
	}
	if c.Roles.Escalation != "" {
		return c.known("roles.escalation refers to", c.Roles.Escalation)
	}
	return nil
}

func (c *Config) validateRouting() error {
	for _, name := range c.Routing.Pool {
		if err := c.known("routing.pool:", name); err != nil {
			return err
		}
	}
	for _, level := range sortedKeys(c.Routing.ByDifficulty) {
		if !slices.Contains(Difficulties, level) {
			return fmt.Errorf("routing.by_difficulty: %q is not one of %v", level, Difficulties)
		}
		if err := c.known("routing.by_difficulty."+level+":", c.Routing.ByDifficulty[level]); err != nil {
			return err
		}
	}
	return nil
}

// validateFallbacks checks every fallback names a known agent and that no
// chain of fallbacks loops back on itself.
func (c *Config) validateFallbacks() error {
	fb := c.Resilience.Fallbacks
	for _, from := range sortedKeys(fb) {
		if err := c.known("resilience.fallbacks:", from); err != nil {
			return err
		}
		if err := c.known("resilience.fallbacks: "+from+" falls back to", fb[from]); err != nil {
			return err
		}
		seen := map[string]bool{from: true}
		for next, ok := fb[from], true; ok; next, ok = fb[next] {
			if seen[next] {
				return fmt.Errorf("resilience.fallbacks: cycle through %q", next)
			}
			seen[next] = true
		}
	}
	return nil
}

// known returns an error if name is not a configured agent.
func (c *Config) known(context, name string) error {
	if _, ok := c.Agents[name]; !ok {
		return fmt.Errorf("%s unknown agent %q", context, name)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
