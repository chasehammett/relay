package server

// The console: one agent on one task from the panel, through the same
// harness as relay agent. Each session works in its own worktree on a new
// branch (relay/console/<id>) started from the repository's HEAD, so it
// never touches your checkout or the factory's items. When it ends, its
// changes are committed to that branch and the panel shows the diff.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/redact"
	"github.com/chasehammett/relay/internal/workspace"
)

// ConsoleEvent is one line of a session's log.
type ConsoleEvent struct {
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"` // tool, repair, compact, check, truncated, info
	Tool   string    `json:"tool,omitempty"`
	Detail string    `json:"detail,omitempty"`
	Err    bool      `json:"err,omitempty"`
}

// ConsoleSession is one console task.
type ConsoleSession struct {
	ID      string              `json:"id"`
	Agent   string              `json:"agent"`
	Harness string              `json:"harness"`
	Task    string              `json:"task"`
	Branch  string              `json:"branch"`
	Base    string              `json:"base"`
	Status  string              `json:"status"` // running, done, failed, stopped
	Started time.Time           `json:"started"`
	Ended   time.Time           `json:"ended,omitempty"`
	Output  string              `json:"output,omitempty"`
	Error   string              `json:"error,omitempty"`
	Events  []ConsoleEvent      `json:"events"`
	Stats   *agent.HarnessStats `json:"stats,omitempty"`
	CostUSD float64             `json:"cost_usd"`
	Tokens  int64               `json:"tokens"`
	Commit  bool                `json:"committed"`
	Diff    string              `json:"diff,omitempty"`
	cancel  context.CancelFunc
}

type consoles struct {
	mu   sync.Mutex
	all  map[string]*ConsoleSession
	keep int
}

func (c *consoles) get(id string) (*ConsoleSession, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.all[id]
	if !ok {
		return nil, false
	}
	cp := *s
	cp.Events = append([]ConsoleEvent(nil), s.Events...)
	return &cp, true
}

func (c *consoles) update(id string, f func(*ConsoleSession)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.all[id]; ok {
		f(s)
	}
}

func (s *Server) consolesInit() *consoles {
	s.conOnce.Do(func() { s.con = &consoles{all: map[string]*ConsoleSession{}, keep: 50} })
	return s.con
}

// startConsole begins a session and returns it at once; the work runs in
// the background and streams over /api/events.
func (s *Server) startConsole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Agent string `json:"agent"`
		Task  string `json:"task"`
		Check string `json:"check"` // "gates" (default) or "none"
		Shell bool   `json:"shell"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	in.Task = strings.TrimSpace(in.Task)
	if in.Task == "" {
		fail(w, http.StatusBadRequest, errors.New("a task is required"))
		return
	}
	cfg, _ := s.F.Config()
	if in.Agent == "" {
		in.Agent = cfg.Roles.Worker
	}
	spec, ok := cfg.Agents[in.Agent]
	if !ok {
		fail(w, http.StatusBadRequest, fmt.Errorf("no agent named %q", in.Agent))
		return
	}
	if in.Shell {
		spec.AllowShell = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	a, err := config.Build(ctx, in.Agent, spec)
	if err != nil {
		cancel()
		fail(w, http.StatusBadRequest, err)
		return
	}
	base, err := workspace.Head(r.Context(), s.F.Repo)
	if err != nil {
		cancel()
		fail(w, http.StatusBadRequest, err)
		return
	}
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	id := time.Now().Format("0102-150405") + "-" + hex.EncodeToString(b)
	sess := &ConsoleSession{ID: id, Agent: in.Agent, Harness: harnessName(a), Task: in.Task, Branch: "relay/console/" + id,
		Base: base, Status: "running", Started: time.Now(), Events: []ConsoleEvent{}, cancel: cancel}
	c := s.consolesInit()
	c.mu.Lock()
	c.all[id] = sess
	c.trimLocked()
	c.mu.Unlock()
	var gs []config.Gate
	if in.Check != "none" {
		gs = cfg.Gates
	}
	go s.runConsole(ctx, cancel, id, a, gs)
	reply(w, sess)
}

func harnessName(a agent.Agent) string {
	if h := agent.HarnessOf(a); h != "" {
		return h
	}
	return "cli"
}

func (c *consoles) trimLocked() {
	if len(c.all) <= c.keep {
		return
	}
	var ids []string
	for id, s := range c.all {
		if s.Status != "running" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids[:max(0, len(c.all)-c.keep)] {
		delete(c.all, id)
	}
}

func (s *Server) consoleEvent(id string, e ConsoleEvent) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	s.con.update(id, func(cs *ConsoleSession) { cs.Events = append(cs.Events, e) })
	s.F.Store.Emit(factory.Event{Kind: "console", Item: id, Detail: e.Kind})
}

func (s *Server) runConsole(ctx context.Context, cancel context.CancelFunc, id string, a agent.Agent, gs []config.Gate) {
	defer cancel()
	sess, _ := s.con.get(id)
	dir := filepath.Join(s.F.Repo, ".relay", "console", id)
	finish := func(f func(*ConsoleSession)) {
		s.con.update(id, func(cs *ConsoleSession) {
			cs.Ended = time.Now()
			f(cs)
		})
		s.F.Store.Emit(factory.Event{Kind: "console", Item: id, Status: "ended"})
		if cs, ok := s.con.get(id); ok {
			b, _ := json.MarshalIndent(cs, "", "  ")
			_ = os.WriteFile(dir+".json", b, 0o644)
		}
	}
	if err := workspace.CheckoutNew(ctx, s.F.Repo, dir, sess.Branch, sess.Base); err != nil {
		finish(func(cs *ConsoleSession) { cs.Status, cs.Error = "failed", err.Error() })
		return
	}
	defer workspace.Uncheckout(context.Background(), s.F.Repo, dir)
	s.consoleEvent(id, ConsoleEvent{Kind: "info", Detail: fmt.Sprintf("%s (%s) on %s", sess.Agent, sess.Harness, sess.Branch)})
	req := agent.Request{Role: "console", Task: id, Prompt: sess.Task, Dir: dir,
		Trace: func(e agent.HarnessEvent) {
			if e.Kind != "turn" {
				s.consoleEvent(id, ConsoleEvent{Kind: e.Kind, Tool: e.Tool, Detail: e.Detail, Err: e.Err})
			}
		}}
	if len(gs) > 0 {
		req.Check = func(ctx context.Context) (string, bool) {
			changed, _ := workspace.Changed(ctx, dir)
			res, ok := gates.RunScoped(ctx, dir, gs, changed)
			return redact.String(gates.Report(res)), ok
		}
	}
	res, runErr := a.Run(ctx, req)
	committed, _ := workspace.CommitAll(context.Background(), dir, "relay console: "+firstLine(sess.Task))
	diff, _ := workspace.DiffRange(context.Background(), s.F.Repo, sess.Base, sess.Branch)
	finish(func(cs *ConsoleSession) {
		cs.Output, cs.Stats, cs.CostUSD = res.Output, res.Harness, res.CostUSD
		cs.Tokens = res.InputTokens + res.OutputTokens
		cs.Commit, cs.Diff = committed, capText(redact.String(diff), 400000)
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			cs.Status = "stopped"
		case runErr != nil:
			cs.Status, cs.Error = "failed", redact.String(runErr.Error())
		default:
			cs.Status = "done"
		}
	})
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 72 {
		s = s[:72]
	}
	return s
}

func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n[... diff truncated]\n"
}

func (s *Server) listConsoles(w http.ResponseWriter, _ *http.Request) {
	c := s.consolesInit()
	c.mu.Lock()
	out := make([]ConsoleSession, 0, len(c.all))
	for _, cs := range c.all {
		cp := *cs
		cp.Events, cp.Diff = nil, ""
		out = append(out, cp)
	}
	c.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Started.After(out[j].Started) })
	reply(w, out)
}

func (s *Server) getConsole(w http.ResponseWriter, r *http.Request) {
	cs, ok := s.consolesInit().get(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, errors.New("no such console session"))
		return
	}
	reply(w, cs)
}

func (s *Server) stopConsole(w http.ResponseWriter, r *http.Request) {
	c := s.consolesInit()
	c.mu.Lock()
	cs, ok := c.all[r.PathValue("id")]
	if ok && cs.cancel != nil {
		cs.cancel()
	}
	c.mu.Unlock()
	if !ok {
		fail(w, http.StatusNotFound, errors.New("no such console session"))
		return
	}
	reply(w, map[string]bool{"stopping": true})
}

// itemDiff is the item's change so far: its base to its branch.
func (s *Server) itemDiff(w http.ResponseWriter, r *http.Request) {
	it, err := s.F.Store.Get(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	if it.Branch == "" {
		reply(w, map[string]string{"diff": ""})
		return
	}
	d, err := workspace.DiffRange(r.Context(), s.F.Repo, it.Base, it.Branch)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	reply(w, map[string]string{"diff": capText(redact.String(d), 400000), "branch": it.Branch})
}

func (s *Server) itemActivity(w http.ResponseWriter, r *http.Request) {
	if _, err := s.F.Store.Get(r.PathValue("id")); err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	reply(w, s.F.Store.ActivityOf(r.PathValue("id")))
}
