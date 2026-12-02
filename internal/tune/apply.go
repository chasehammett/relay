package tune

import (
	"encoding/json"
	"fmt"
)

// Apply writes the suggestion into a config file's JSON, leaving everything
// else as the user wrote it (paths stay relative, unknown keys survive).
func Apply(raw []byte, s *Suggestion) ([]byte, error) {
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	agents, _ := cfg["agents"].(map[string]any)
	for _, name := range append([]string{s.Worker, s.Escalation, s.Fallback}, s.Pool...) {
		if name == "" {
			continue
		}
		if _, ok := agents[name]; !ok {
			return nil, fmt.Errorf("agent %q from the eval is not defined in this config", name)
		}
	}
	roles := section(cfg, "roles")
	roles["worker"] = s.Worker
	if s.Escalation != "" {
		roles["escalation"] = s.Escalation
	} else {
		delete(roles, "escalation")
	}
	routing := section(cfg, "routing")
	if len(s.Pool) > 0 {
		routing["pool"] = s.Pool
		routing["rotate_on_retry"] = s.RotateOnRetry
	} else {
		delete(routing, "pool")
		delete(routing, "rotate_on_retry")
	}
	if len(routing) == 0 {
		delete(cfg, "routing")
	}
	if s.Fallback != "" {
		res := section(cfg, "resilience")
		fb, _ := res["fallbacks"].(map[string]any)
		if fb == nil {
			fb = map[string]any{}
		}
		fb[s.Worker] = s.Fallback
		res["fallbacks"] = fb
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func section(cfg map[string]any, key string) map[string]any {
	m, _ := cfg[key].(map[string]any)
	if m == nil {
		m = map[string]any{}
		cfg[key] = m
	}
	return m
}
