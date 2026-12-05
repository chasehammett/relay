package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "T"}, {"config", "user.email", "t@example.com"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	c := exec.Command("sh", "-c", "git add -A && git commit -qm init")
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return dir
}

func TestRecordAndReplayCalls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "calls.jsonl")
	fx, err := CreateFixture(path)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	inner := Func{ID: "w", F: func(_ context.Context, r Request) (Result, error) {
		calls++
		if calls == 1 {
			return Result{CostUSD: 0.5}, &HTTPError{Status: 503}
		}
		os.WriteFile(filepath.Join(r.Dir, "a.txt"), []byte("two\n"), 0o644)
		os.WriteFile(filepath.Join(r.Dir, "new.bin"), []byte{0, 1, 2, 255}, 0o644)
		return Result{Output: "done", CostUSD: 1.25, InputTokens: 10}, nil
	}}
	rec := Recorder{Agent: inner, Fixture: fx}
	src := gitRepo(t)
	if _, err := rec.Run(context.Background(), Request{Role: "worker", Task: "t1", Dir: src}); err == nil {
		t.Fatal("first call should fail")
	}
	if res, err := rec.Run(context.Background(), Request{Role: "worker", Task: "t1", Dir: src}); err != nil || res.Output != "done" {
		t.Fatal(err)
	}
	fx.Close()

	// The real index of the recorded checkout was never touched.
	if out, _ := exec.Command("git", "-C", src, "diff", "--cached", "--name-only").Output(); len(out) != 0 {
		t.Fatalf("recording staged files: %s", out)
	}

	play, err := OpenFixture(path)
	if err != nil {
		t.Fatal(err)
	}
	r := Replay{ID: "w", Fixture: play}
	dst := gitRepo(t)
	res, err := r.Run(context.Background(), Request{Role: "worker", Task: "t1", Dir: dst})
	if err == nil || !Transport(err) || res.CostUSD != 0.5 {
		t.Fatalf("first replayed call should be the same transport failure: %v %+v", err, res)
	}
	res, err = r.Run(context.Background(), Request{Role: "worker", Task: "t1", Dir: dst})
	if err != nil || res.Output != "done" || res.CostUSD != 1.25 || res.InputTokens != 10 {
		t.Fatalf("%v %+v", err, res)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(b) != "two\n" {
		t.Fatalf("change not replayed: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "new.bin")); len(b) != 4 || b[3] != 255 {
		t.Fatalf("binary file not replayed: %v", b)
	}
	if _, err := r.Run(context.Background(), Request{Role: "worker", Task: "t1", Dir: dst}); !errors.Is(err, ErrNotRecorded) {
		t.Fatalf("a call beyond the recording must say so, got %v", err)
	}
	if len(play.Unused()) != 0 {
		t.Fatalf("unused %v", play.Unused())
	}
}
