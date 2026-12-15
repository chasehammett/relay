package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimitedCapsCallsInFlight(t *testing.T) {
	var now, peak atomic.Int32
	a := NewLimited(Func{ID: "m", F: func(context.Context, Request) (Result, error) {
		n := now.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		return Result{}, nil
	}}, 3)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); a.Run(context.Background(), Request{}) }()
	}
	wg.Wait()
	if peak.Load() != 3 {
		t.Fatalf("peak = %d, want 3", peak.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	full := NewLimited(Func{ID: "m", F: func(ctx context.Context, _ Request) (Result, error) { <-ctx.Done(); return Result{}, nil }}, 1)
	go full.Run(context.Background(), Request{})
	time.Sleep(10 * time.Millisecond)
	cancel()
	if _, err := full.Run(ctx, Request{}); err == nil {
		t.Error("a waiting call should give up when its context ends")
	}
}
