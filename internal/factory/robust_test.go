package factory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/workspace"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}

// A retry right after a cancel waits for the old visit to stop, and the old
// visit's result is not recorded against the new one.
func TestRetryWaitsForTheCanceledVisit(t *testing.T) {
	r := newRig(t, config.Factory{Stages: []config.Stage{{Name: "publish", Kind: config.StagePublish}}}, map[string]*scripted{})
	var now, peak, calls atomic.Int32
	r.f.Publish = func(ctx context.Context, _ *Item, _ config.Stage, _ func(string)) (PublishResult, error) {
		if n := now.Add(1); n > peak.Load() {
			peak.Store(n)
		}
		defer now.Add(-1)
		if calls.Add(1) == 1 {
			<-ctx.Done()
			time.Sleep(150 * time.Millisecond) // slow to stop
			return PublishResult{}, ctx.Err()
		}
		return PublishResult{Passed: true, Summary: "ok"}, nil
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.f.Run(ctx); close(done) }()
	defer func() { stop(); <-done }()
	it, _ := r.f.Add("Feature", "")
	eventually(t, "the station started", func() bool { return calls.Load() == 1 })
	if _, err := r.f.Cancel(it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.f.Retry(it.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the retry passed", func() bool { x, _ := r.f.Store.Get(it.ID); return x.Status == Done })
	x, _ := r.f.Store.Get(it.ID)
	if peak.Load() != 1 || len(x.History) != 2 || x.History[0].Result != "canceled-retried" || x.History[1].Result != "pass" {
		t.Fatalf("peak %d, history %+v", peak.Load(), x.History)
	}
}

// Stopping relay is not the station's fault, however often it happens.
func TestStoppingRelayIsNotAnError(t *testing.T) {
	r := newRig(t, config.Factory{Stages: []config.Stage{{Name: "publish", Kind: config.StagePublish}}}, map[string]*scripted{})
	var calls atomic.Int32
	r.f.Publish = func(ctx context.Context, _ *Item, _ config.Stage, _ func(string)) (PublishResult, error) {
		calls.Add(1)
		<-ctx.Done()
		return PublishResult{}, ctx.Err()
	}
	it, _ := r.f.Add("Feature", "")
	for i := range int32(4) {
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { r.f.Run(ctx); close(done) }()
		eventually(t, "the station started", func() bool { return calls.Load() == i+1 })
		stop()
		<-done
		if x, _ := r.f.Store.Get(it.ID); x.Status != Queued {
			t.Fatalf("after stop %d the item is %s: %s", i+1, x.Status, x.Reason)
		}
	}
}

// A build starts from a commit, so edits in the operator's checkout (the
// panel saving relay.json, for one) must not stop it.
func TestBuildsIgnoreUncommittedEdits(t *testing.T) {
	repo := newRepo(t)
	files, _ := os.ReadDir(repo)
	edited := false
	for _, f := range files {
		if !f.IsDir() {
			edited = os.WriteFile(filepath.Join(repo, f.Name()), []byte("edited"), 0o644) == nil
		}
	}
	if !edited {
		t.Fatal("nothing to edit")
	}
	if _, err := workspace.OpenAt(t.Context(), repo, "r1", "HEAD"); err != nil {
		t.Errorf("a factory build: %v", err)
	}
	if _, err := workspace.Open(t.Context(), repo, "r2"); err == nil {
		t.Error("relay run should still ask for a commit first")
	}
}

func TestChecksStopWhatTheyStarted(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	if res, ok := gates.Run(t.Context(), dir, []config.Gate{{Name: "server", Run: "(sleep 3; touch late) & echo up"}}); !ok {
		t.Fatalf("%+v", res)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := agent.Shell(ctx, dir, "sleep 30 | cat", nil); err == nil {
		t.Error("a timeout must fail the check")
	}
	if d := time.Since(start); d > 6*time.Second {
		t.Errorf("took %v", d)
	}
	time.Sleep(max(0, 3500*time.Millisecond-time.Since(start)))
	if _, err := os.Stat(filepath.Join(dir, "late")); err == nil {
		t.Error("a process outlived its check")
	}
}

func TestUnclearVerdictIsNoVerdict(t *testing.T) {
	for _, s := range []string{"VERDICT: PASS or VERDICT: FAIL", "VERDICT: PASS/FAIL", "VERDICT: FAIL\n\nVERDICT: PASS", "> VERDICT: PASS"} {
		if v, ok := verdict(s); ok {
			t.Errorf("%q read as %s", s, v)
		}
	}
	if v, _ := verdict("**VERDICT: FAIL**\n\n> VERDICT: PASS, said the author"); v != "fail" {
		t.Errorf("a quoted line must not count, got %q", v)
	}
	if !strings.Contains(requireVerdict("looks fine. VERDICT soon"), "VERDICT") {
		t.Error("an unclear answer should be asked again")
	}
}
