// The single-agent baseline.

package bench

import (
	"context"
	"strings"

	"github.com/chasehammett/relay/internal/agent"
)

// Solo is the baseline relay has to beat: one agent, one call, the task text,
// no plan, no gates, no verifier.
type Solo struct {
	ID    string
	Agent agent.Agent
}

func (s *Solo) Name() string { return s.ID }

func (s *Solo) Solve(ctx context.Context, in *Instance, dir string, _ int) Attempt {
	prompt := "Resolve this issue in the repository in the current directory. Edit the code; do not commit.\n\n" +
		strings.TrimSpace(in.ProblemStatement)
	res, err := s.Agent.Run(ctx, agent.Request{Role: "solo", Prompt: prompt, Dir: dir})
	return Attempt{CostUSD: res.CostUSD, Duration: res.Duration, Err: err}
}
