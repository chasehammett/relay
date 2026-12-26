package panel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "start"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

// The desktop app tells "not a repository" and "no blueprint" apart, and
// offers the starter config for the second.
func TestOpenNamesWhatIsMissing(t *testing.T) {
	ctx := context.Background()
	plain := t.TempDir()
	cfg := filepath.Join(plain, "relay.json")
	if err := InitFactory(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, cfg, plain, io.Discard); !errors.Is(err, ErrNotRepo) {
		t.Errorf("outside a repository: %v", err)
	}
	repo := gitRepo(t)
	bare := filepath.Join(repo, "relay.json")
	sample, _ := os.ReadFile(cfg)
	noFactory := strings.Split(string(sample), `"factory"`)[0]
	noFactory = strings.TrimRight(strings.TrimSpace(noFactory), ",") + "\n}\n"
	if err := os.WriteFile(bare, []byte(noFactory), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, bare, repo, io.Discard); !errors.Is(err, ErrNoBlueprint) {
		t.Fatalf("no blueprint: %v", err)
	}
	if err := InitFactory(bare); err != nil {
		t.Fatalf("adding the blueprint: %v", err)
	}
	if err := InitFactory(bare); err == nil {
		t.Error("a second blueprint is refused")
	}
	f, err := Open(ctx, bare, repo, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	// Serve answers on the listener and stops when its context ends.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sctx, stop := context.WithCancel(ctx)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- Serve(sctx, f, ln, "tok", func() { close(ready) }) }()
	<-ready
	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/state", nil)
	req.Header.Set("Authorization", "Bearer tok")
	var resp *http.Response
	for i := 0; i < 50; i++ {
		if resp, err = http.DefaultClient.Do(req); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("panel: %v %v", err, resp)
	}
	_ = resp.Body.Close()
	stop()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
	_ = f.Store.Close()
}
