// Dependency scheduling: group tasks into layers that can run in parallel.

package pipeline

import "errors"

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
