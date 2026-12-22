package agent

import "context"

// Limited caps how many calls to an agent run at once. Callers past the cap
// wait their turn (or give up when their context ends). A local inference
// server batches the requests it is given, so relay sends it exactly as many
// as it has slots for: enough to keep the batch full, no more.
type Limited struct {
	Agent
	slots chan struct{}
}

// NewLimited wraps a so at most n calls are in flight.
func NewLimited(a Agent, n int) *Limited {
	return &Limited{Agent: a, slots: make(chan struct{}, max(1, n))}
}

func (l *Limited) Run(ctx context.Context, req Request) (Result, error) {
	select {
	case l.slots <- struct{}{}:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	defer func() { <-l.slots }()
	return l.Agent.Run(ctx, req)
}

// Unwrap returns the wrapped agent.
func (l *Limited) Unwrap() Agent { return l.Agent }

// Cap is the number of calls allowed at once.
func (l *Limited) Cap() int { return cap(l.slots) }

// Provider and Model pass through, so traces still describe the model.
func (l *Limited) Provider() string {
	if d, ok := l.Agent.(Describer); ok {
		return d.Provider()
	}
	return ""
}
func (l *Limited) Model() string {
	if d, ok := l.Agent.(Describer); ok {
		return d.Model()
	}
	return ""
}
