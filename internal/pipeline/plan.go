package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Task is one independently verifiable unit of work produced by the planner.
type Task struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Instructions string   `json:"instructions"`
	Acceptance   string   `json:"acceptance"`
	DependsOn    []string `json:"depends_on,omitempty"`
}

type Plan struct {
	Summary string `json:"summary"`
	Tasks   []Task `json:"tasks"`
}

// Issue is a problem the verifier found; it becomes a fix task next round.
type Issue struct {
	Title        string `json:"title"`
	Instructions string `json:"instructions"`
}

type Verdict struct {
	Pass    bool    `json:"pass"`
	Summary string  `json:"summary"`
	Issues  []Issue `json:"issues"`
}

// Validate checks ids are present and unique, dependencies exist, and there are no cycles.
func (p *Plan) Validate() error {
	if len(p.Tasks) == 0 {
		return errors.New("plan has no tasks")
	}
	seen := map[string]bool{}
	for _, t := range p.Tasks {
		if t.ID == "" || strings.ContainsAny(t.ID, " /\\:~^?*[") {
			return fmt.Errorf("task id %q is empty or not branch-safe", t.ID)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate task id %q", t.ID)
		}
		seen[t.ID] = true
		if strings.TrimSpace(t.Instructions) == "" {
			return fmt.Errorf("task %s has no instructions", t.ID)
		}
	}
	for _, t := range p.Tasks {
		for _, d := range t.DependsOn {
			if !seen[d] {
				return fmt.Errorf("task %s depends on unknown task %q", t.ID, d)
			}
		}
	}
	_, err := Waves(p.Tasks)
	return err
}

// Waves orders tasks into dependency layers (Kahn's algorithm). Tasks in a wave
// can run in parallel; each wave starts from the integration tip left by the last.
func Waves(tasks []Task) ([][]Task, error) {
	byID := map[string]Task{}
	indeg := map[string]int{}
	children := map[string][]string{}
	for _, t := range tasks {
		byID[t.ID] = t
		indeg[t.ID] += 0
		for _, d := range t.DependsOn { // forward references are fine; unknown ids are caught by Validate
			indeg[t.ID]++
			children[d] = append(children[d], t.ID)
		}
	}
	var waves [][]Task
	var ready []string
	for _, t := range tasks { // keep planner order inside a wave
		if indeg[t.ID] == 0 {
			ready = append(ready, t.ID)
		}
	}
	done := 0
	for len(ready) > 0 {
		var wave []Task
		var next []string
		for _, id := range ready {
			wave = append(wave, byID[id])
			done++
			for _, c := range children[id] {
				indeg[c]--
				if indeg[c] == 0 {
					next = append(next, c)
				}
			}
		}
		waves = append(waves, wave)
		ready = next
	}
	if done != len(tasks) {
		return nil, errors.New("plan has a dependency cycle")
	}
	return waves, nil
}

// decodeJSON pulls the first JSON object that decodes into v out of model
// output, tolerating prose and ```json fences around it.
func decodeJSON(s string, v any) error {
	candidates := []string{}
	if i := strings.Index(s, "```json"); i >= 0 {
		rest := s[i+len("```json"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			candidates = append(candidates, rest[:j])
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '{' {
			candidates = append(candidates, s[i:])
		}
	}
	var lastErr error = errors.New("no JSON object found in agent output")
	for _, c := range candidates {
		dec := json.NewDecoder(strings.NewReader(c))
		if err := dec.Decode(v); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	return lastErr
}
