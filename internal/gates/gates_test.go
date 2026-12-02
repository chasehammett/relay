package gates

import (
	"context"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func TestRunStopsAtFirstFailure(t *testing.T) {
	gs := []config.Gate{
		{Name: "ok", Run: "true"},
		{Name: "bad", Run: "echo broken test; exit 1"},
		{Name: "never", Run: "touch ran"},
	}
	rs, ok := Run(context.Background(), t.TempDir(), gs)
	if ok || len(rs) != 2 || rs[1].Passed || !strings.Contains(rs[1].Output, "broken test") {
		t.Fatalf("got ok=%v %+v", ok, rs)
	}
	rep := Report(rs)
	if !strings.Contains(rep, "gate ok: PASS") || !strings.Contains(rep, "gate bad: FAIL") {
		t.Fatalf("report: %s", rep)
	}
}

func TestNoGatesPass(t *testing.T) {
	if _, ok := Run(context.Background(), t.TempDir(), nil); !ok {
		t.Fatal("no gates should pass")
	}
}
