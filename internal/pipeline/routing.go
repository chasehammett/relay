package pipeline

// Routing: which worker gets each attempt of a task.
//
//   - A task the planner tagged with a difficulty that has a configured route
//     (e.g. hard -> claude) uses that agent for every worker attempt.
//   - Otherwise tasks are spread across the pool round robin, in plan order.
//   - With rotate_on_retry, each retry goes to the next pool member, so a task
//     one model is stuck on gets a different model's attempt.
//
// Escalation attempts are appended after these by runTask.

import "github.com/chasehammett/relay/internal/agent"

func (p *Pipeline) workerSchedule(t Task, slot int) ([]agent.Agent, string) {
	n := p.Cfg.MaxAttempts
	schedule := make([]agent.Agent, 0, n+p.Cfg.EscalationAttempts)
	if a, ok := p.Routes[t.Difficulty]; ok && t.Difficulty != "" {
		for i := 0; i < n; i++ {
			schedule = append(schedule, a)
		}
		return schedule, "difficulty:" + t.Difficulty
	}
	pool := p.Pool
	if len(pool) == 0 {
		pool = []agent.Agent{p.Worker}
	}
	start := slot % len(pool)
	for i := 0; i < n; i++ {
		k := start
		if p.Cfg.Routing.RotateOnRetry {
			k = (start + i) % len(pool)
		}
		schedule = append(schedule, pool[k])
	}
	return schedule, "pool"
}
