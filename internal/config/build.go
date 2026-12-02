// Turning config entries into live agents.

package config

import (
	"context"
	"fmt"
	"time"

	"github.com/chasehammett/relay/internal/agent"
)

// Build turns a spec into a live agent.
func Build(ctx context.Context, name string, s AgentSpec) (agent.Agent, error) {
	switch s.Type {
	case "cli":
		return &agent.CLI{ID: name, Command: s.Command, Stdin: s.Stdin, Env: s.Env,
			Timeout: time.Duration(s.TimeoutMinutes) * time.Minute}, nil
	case "bedrock":
		client, err := agent.NewBedrockClient(ctx, s.Region, s.Profile)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", name, err)
		}
		return &agent.Bedrock{ID: name, ModelID: s.ModelID, Client: client, MaxTurns: s.MaxTurns,
			MaxTokens: s.MaxTokens, PriceInMTok: s.PriceInPerMTok, PriceOutMT: s.PriceOutPerMTok,
			AllowShell: s.AllowShell}, nil
	}
	return nil, fmt.Errorf("agent %s: unknown type %q", name, s.Type)
}

// RoleAgents holds the live agent for each role. Escalation may be nil.
// Fallbacks maps an agent's name to the live agent that replaces it when it
// keeps failing.
type RoleAgents struct {
	Planner, Worker, Escalation, Verifier agent.Agent
	Fallbacks                             map[string]agent.Agent
}

// BuildRoles constructs each named agent once and assigns it to its roles.
func BuildRoles(ctx context.Context, c *Config) (RoleAgents, error) {
	built := map[string]agent.Agent{}
	get := func(name string) (agent.Agent, error) {
		if name == "" {
			return nil, nil
		}
		if a, ok := built[name]; ok {
			return a, nil
		}
		a, err := Build(ctx, name, c.Agents[name])
		if err != nil {
			return nil, err
		}
		built[name] = a
		return a, nil
	}
	var r RoleAgents
	var err error
	if r.Planner, err = get(c.Roles.Planner); err != nil {
		return r, err
	}
	if r.Worker, err = get(c.Roles.Worker); err != nil {
		return r, err
	}
	if r.Escalation, err = get(c.Roles.Escalation); err != nil {
		return r, err
	}
	if r.Verifier, err = get(c.Roles.Verifier); err != nil {
		return r, err
	}
	for from, to := range c.Resilience.Fallbacks {
		fb, err := get(to)
		if err != nil {
			return r, err
		}
		if r.Fallbacks == nil {
			r.Fallbacks = map[string]agent.Agent{}
		}
		r.Fallbacks[from] = fb
	}
	return r, nil
}
