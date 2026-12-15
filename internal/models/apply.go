package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chasehammett/relay/internal/config"
)

// Apply writes the plan's serving files under repo and merges its agents
// into the config at cfgPath (created if missing). Keys relay does not know
// are kept. With factory set, a config without a blueprint gets one whose
// stations use the plan's agents; an existing blueprint is left alone.
// An existing agent with one of the plan's names is replaced only when
// replace is set. It returns the paths it wrote.
func Apply(p Plan, repo, cfgPath string, factory func(small, big string) config.Factory, replace bool) ([]string, error) {
	raw := map[string]json.RawMessage{}
	if b, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(b, &raw); err != nil {
			return nil, fmt.Errorf("%s: %w", cfgPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	agents := map[string]json.RawMessage{}
	if a, ok := raw["agents"]; ok {
		if err := json.Unmarshal(a, &agents); err != nil {
			return nil, fmt.Errorf("%s agents: %w", cfgPath, err)
		}
	}
	if !replace {
		if err := clash(p, agents, cfgPath); err != nil {
			return nil, err
		}
	}
	out, err := merge(p, raw, agents, factory)
	if err != nil {
		return nil, err
	}
	if _, err := config.Parse(out, filepath.Dir(cfgPath)); err != nil {
		return nil, fmt.Errorf("the merged config would not load: %w", err)
	}
	wrote, err := writeFiles(p, repo)
	if err != nil {
		return wrote, err
	}
	if err := WriteFileAtomic(cfgPath, out); err != nil {
		return wrote, err
	}
	return append(wrote, cfgPath), nil
}

// clash refuses to overwrite an agent that is not the same server.
func clash(p Plan, agents map[string]json.RawMessage, cfgPath string) error {
	for name, want := range p.Agents {
		b, ok := agents[name]
		if !ok {
			continue
		}
		var old config.AgentSpec
		_ = json.Unmarshal(b, &old)
		if old.Type != "openai" || old.BaseURL != want.BaseURL || old.ModelID != want.ModelID {
			return fmt.Errorf("%s already has an agent named %s that is not this server; remove or rename it, or replace it (relay setup -replace)", cfgPath, name)
		}
	}
	return nil
}

// merge adds the plan's agents, and roles, gates and a blueprint where the
// config has none.
func merge(p Plan, raw, agents map[string]json.RawMessage, factory func(small, big string) config.Factory) ([]byte, error) {
	for name, spec := range p.Agents {
		b, _ := json.Marshal(spec)
		agents[name] = b
	}
	raw["agents"], _ = json.Marshal(agents)
	if _, ok := raw["roles"]; !ok {
		raw["roles"], _ = json.Marshal(config.Roles{Planner: p.Big, Worker: p.Small, Escalation: nilIfSame(p.Big, p.Small), Verifier: p.Big})
	}
	if _, ok := raw["gates"]; !ok {
		raw["gates"] = json.RawMessage("[]")
	}
	if _, ok := raw["factory"]; !ok && factory != nil {
		raw["factory"], _ = json.Marshal(factory(p.Small, p.Big))
	}
	return MarshalConfig(raw)
}

func writeFiles(p Plan, repo string) ([]string, error) {
	var wrote []string
	paths := make([]string, 0, len(p.Files))
	for k := range p.Files {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return wrote, err
		}
		if err := os.WriteFile(full, []byte(p.Files[rel]), 0o644); err != nil {
			return wrote, err
		}
		wrote = append(wrote, full)
	}
	return wrote, nil
}

func nilIfSame(a, b string) string {
	if a == b {
		return ""
	}
	return a
}

// MarshalConfig writes a config map with a stable, readable key order.
func MarshalConfig(raw map[string]json.RawMessage) ([]byte, error) {
	order := []string{"agents", "roles", "gates", "factory", "routing", "resilience"}
	seen := map[string]bool{}
	var keys []string
	for _, k := range order {
		if _, ok := raw[k]; ok {
			keys = append(keys, k)
			seen[k] = true
		}
	}
	var rest []string
	for k := range raw {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		var v any
		if err := json.Unmarshal(raw[k], &v); err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		vb, err := json.MarshalIndent(v, "  ", "  ")
		if err != nil {
			return nil, err
		}
		kb, _ := json.Marshal(k)
		fmt.Fprintf(&b, "  %s: %s", kb, vb)
		if i < len(keys)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

// WriteFileAtomic writes via a temporary file and a rename.
func WriteFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
