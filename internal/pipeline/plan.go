package pipeline

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/chasehammett/relay/internal/config"
)

// Task is one independently verifiable unit of work produced by the planner.
type Task struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Instructions string   `json:"instructions"`
	Acceptance   string   `json:"acceptance"`
	DependsOn    []string `json:"depends_on,omitempty"`
	// Difficulty is the planner's estimate: easy, medium or hard. Routing can
	// send hard tasks straight to a stronger worker. Optional.
	Difficulty string `json:"difficulty,omitempty"`
}

type Plan struct {
	Summary string `json:"summary"`
	Tasks   []Task `json:"tasks"`
}

// Validate checks ids are present and unique, dependencies exist, and there are no cycles.
func (p *Plan) Validate() error {
	if len(p.Tasks) == 0 {
		return errors.New("plan has no tasks")
	}
	seen := map[string]bool{}
	for _, t := range p.Tasks {
		if t.Difficulty != "" && !slices.Contains(config.Difficulties, t.Difficulty) {
			return fmt.Errorf("task %s: difficulty %q is not one of %v", t.ID, t.Difficulty, config.Difficulties)
		}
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
