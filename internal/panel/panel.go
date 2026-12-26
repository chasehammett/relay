// Package panel opens a repository's line and serves its control panel. The
// relay command (serve, desktop, factory) and the desktop app share it.
package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/models"
	"github.com/chasehammett/relay/internal/server"
	"github.com/chasehammett/relay/internal/workflows"
	"github.com/chasehammett/relay/internal/workspace"
)

// ErrNoBlueprint means the config has no factory section.
var ErrNoBlueprint = errors.New("no factory blueprint")

// ErrNotRepo means the folder is not inside a git repository.
var ErrNotRepo = errors.New("not inside a git repository")

// Open loads cfgPath, finds the repository dir belongs to and opens its
// line. log receives the foreman's progress lines.
func Open(ctx context.Context, cfgPath, dir string, log io.Writer) (*factory.Foreman, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	if cfg.Factory == nil {
		return nil, fmt.Errorf("%s: %w; add the default one with relay init -factory -c %s, or run relay setup -write", cfgPath, ErrNoBlueprint, cfgPath)
	}
	root, err := workspace.Root(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("%s is %w: %v", dir, ErrNotRepo, err)
	}
	store, err := factory.OpenStore(filepath.Join(root, ".relay", "factory"))
	if err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(cfgPath)
	f, err := factory.NewForeman(root, cfg, abs, store, func(c *config.Config) *config.Builder {
		return config.NewBuilder(ctx, c, nil)
	})
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	f.Log = log
	forge.Connect(f)
	return f, nil
}

// Serve runs the line and the panel on ln until ctx ends, then stops the
// server and waits for running stations to finish. ready, if set, is
// called once the panel is serving.
func Serve(ctx context.Context, f *factory.Foreman, ln net.Listener, token string, ready func()) error {
	srv := &http.Server{Handler: (&server.Server{F: f, Token: token}).Handler(), ReadHeaderTimeout: 10 * time.Second}
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() { f.Run(lctx); close(done) }()
	go forge.Watch(lctx, f, func(ctx context.Context) (*forge.Client, error) { return forge.Open(ctx, f.Repo, "") }, 20*time.Second)
	go func() {
		<-lctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if ready != nil {
		ready()
	}
	err := srv.Serve(ln)
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Starter is the sample config with the checks that fit the repository in dir.
func Starter(dir string) ([]byte, error) {
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(config.Sample), &raw); err != nil {
		return nil, err
	}
	raw["gates"], _ = json.Marshal(workflows.Gates(dir))
	return models.MarshalConfig(raw)
}

// InitFactory adds the default blueprint to the config at path, creating the
// starter config first if there is none. Its stations use the worker role
// for cheap work and the verifier role for reviews.
func InitFactory(path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		b, err = Starter(filepath.Dir(path))
	}
	if err != nil {
		return err
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if _, ok := raw["factory"]; ok {
		return fmt.Errorf("%s already has a factory blueprint", path)
	}
	var roles config.Roles
	_ = json.Unmarshal(raw["roles"], &roles)
	if roles.Worker == "" || roles.Verifier == "" {
		return fmt.Errorf("%s needs roles.worker and roles.verifier for the default blueprint", path)
	}
	raw["factory"], _ = json.Marshal(factory.DefaultBlueprint(roles.Worker, roles.Verifier))
	out, err := models.MarshalConfig(raw)
	if err != nil {
		return err
	}
	if _, err := config.Parse(out, filepath.Dir(path)); err != nil {
		return err
	}
	return models.WriteFileAtomic(path, out)
}
