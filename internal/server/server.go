// Package server is relay's control panel: a JSON API over the factory and
// an embedded web UI. relay serve and relay desktop both use it.
//
// Security model: the panel binds to loopback by default. Binding anywhere
// else (a VPS) requires a token; every /api call must carry it as a Bearer
// header. The UI keeps the token in sessionStorage and sends it as a header,
// never a cookie, so other sites cannot ride on it (no CSRF surface).
package server

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/models"
)

//go:embed ui
var uiFiles embed.FS

// Server serves the panel for one factory.
type Server struct {
	F     *factory.Foreman
	Token string // required on /api when set
	// Detect inspects the machine for the models page; tests replace it.
	Detect func(context.Context) models.Hardware

	// Forge opens the repository's host; tests replace it.
	Forge func(context.Context) (*forge.Client, error)

	cfgMu sync.Mutex // serialises config edits

	conOnce sync.Once
	con     *consoles
}

// Handler returns the panel's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	ui, _ := fs.Sub(uiFiles, "ui")
	mux.Handle("/", http.FileServerFS(ui))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/state", s.state)
	api.HandleFunc("GET /api/events", s.events)
	api.HandleFunc("POST /api/items", s.addItem)
	api.HandleFunc("GET /api/items/{id}", s.getItem)
	api.HandleFunc("GET /api/items/{id}/artifacts/{name}", s.artifact)
	api.HandleFunc("POST /api/items/{id}/{action}", s.itemAction)
	api.HandleFunc("POST /api/line/{action}", s.line)
	api.HandleFunc("PUT /api/config/factory", s.putFactory)
	api.HandleFunc("PUT /api/config/agents/{name}", s.putAgent)
	api.HandleFunc("DELETE /api/config/agents/{name}", s.deleteAgent)
	api.HandleFunc("PUT /api/config/roles", s.putRoles)
	api.HandleFunc("GET /api/items/{id}/diff", s.itemDiff)
	api.HandleFunc("GET /api/items/{id}/activity", s.itemActivity)
	api.HandleFunc("GET /api/activity", func(w http.ResponseWriter, _ *http.Request) { reply(w, s.F.Store.Recent(120)) })
	api.HandleFunc("GET /api/console", s.listConsoles)
	api.HandleFunc("POST /api/console", s.startConsole)
	api.HandleFunc("GET /api/console/{id}", s.getConsole)
	api.HandleFunc("POST /api/console/{id}/stop", s.stopConsole)
	api.HandleFunc("GET /api/tree", s.tree)
	api.HandleFunc("GET /api/file", s.file)
	api.HandleFunc("GET /api/graph", s.graph)
	api.HandleFunc("GET /api/lessons", s.lessons)
	api.HandleFunc("GET /api/search", s.search)
	api.HandleFunc("GET /api/tags", s.tags)
	api.HandleFunc("GET /api/hardware", s.hardware)
	api.HandleFunc("POST /api/setup", s.setup)
	api.HandleFunc("GET /api/skills", s.listSkills)
	api.HandleFunc("GET /api/skill", s.getSkill)
	api.HandleFunc("GET /api/forge", s.forgeStatus)
	api.HandleFunc("POST /api/forge/import", s.forgeImport)
	api.HandleFunc("POST /api/items/{id}/change", s.openChange)
	api.HandleFunc("GET /api/workflows", s.workflows)
	api.HandleFunc("POST /api/workflows", s.addWorkflow)
	api.HandleFunc("POST /api/workflows/ci", s.writeCI)
	mux.Handle("/api/", s.auth(api))
	return headers(mux)
}

func headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) auth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				fail(w, http.StatusUnauthorized, errors.New("a valid token is required"))
				return
			}
		} else if err := localCaller(r); err != nil {
			fail(w, http.StatusForbidden, err)
			return
		}
		// Every write needs this header, even one without a body: another site
		// cannot send it without asking first, and relay never says yes.
		if r.Method != http.MethodGet && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			fail(w, http.StatusUnsupportedMediaType, errors.New("send JSON"))
			return
		}
		h.ServeHTTP(w, r)
	})
}

// localCaller guards a panel that has no token. The Host must be this
// machine's own name, so a site that points its domain at 127.0.0.1 is
// refused, and a write must not come from another site's page.
func localCaller(r *http.Request) error {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return errors.New("without a token the panel only answers on localhost; start it with -token to use another name")
	}
	if r.Method == http.MethodGet {
		return nil
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return errors.New("this request came from another site")
	}
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || !strings.EqualFold(u.Host, r.Host) {
			return errors.New("this request came from another site")
		}
	}
	return nil
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// AgentView is an agent as the panel shows it. Secrets are never sent:
// API keys live in the environment and only the variable's name is shown.
type AgentView struct {
	Name string `json:"name"`
	config.AgentSpec
}

type stateReply struct {
	Stopped bool              `json:"stopped"`
	Why     string            `json:"why,omitempty"`
	Items   []*factory.Item   `json:"items"`
	Factory *config.Factory   `json:"factory"`
	Agents  []AgentView       `json:"agents"`
	Roles   config.Roles      `json:"roles"`
	Stats   factory.Stats     `json:"stats"`
	Config  string            `json:"config_path"`
	Kinds   []string          `json:"kinds"`
	Books   map[string]string `json:"playbooks"` // stage -> resolved source
	Lint    []string          `json:"lint"`      // blueprint warnings
	Mermaid string            `json:"mermaid"`
	Now     time.Time         `json:"now"`
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	cfg, path := s.F.Config()
	stopped, why := s.F.Line()
	items := s.F.Store.List()
	var names []string
	books := map[string]string{}
	for _, st := range cfg.Factory.Stages {
		names = append(names, st.Name)
		if st.Kind == config.StageAgent {
			books[st.Name] = factory.ResolvePlaybook(st.Playbook, st.Name, cfg.Factory.PlaybooksDir, s.F.Repo).Source
		}
	}
	reply(w, stateReply{Stopped: stopped, Why: why, Items: items, Factory: cfg.Factory, Agents: agentViews(cfg),
		Roles: cfg.Roles, Stats: factory.Compute(items, names), Config: path, Books: books, Now: time.Now(), Lint: cfg.Factory.Lint(), Mermaid: cfg.Factory.Mermaid(),
		Kinds: []string{config.StageAgent, config.StageRelay, config.StageGate, config.StageHuman, config.StagePublish}})
}

func agentViews(cfg *config.Config) []AgentView {
	out := []AgentView{}
	for _, n := range sortedKeys(cfg.Agents) {
		a := cfg.Agents[n]
		a.Headers = redactHeaders(a.Headers)
		out = append(out, AgentView{Name: n, AgentSpec: a})
	}
	return out
}

// redactHeaders hides header values: they often carry keys.
func redactHeaders(h map[string]string) map[string]string {
	if len(h) == 0 {
		return nil
	}
	out := map[string]string{}
	for k := range h {
		out[k] = "(set)"
	}
	return out
}

// events streams item and line events as server-sent events.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := s.F.Store.Subscribe()
	defer s.F.Store.Unsubscribe(ch)
	fmt.Fprint(w, ": connected\n\n")
	fl.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
	}
}

func (s *Server) addItem(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	it, err := s.F.Add(in.Title, in.Description)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	reply(w, it)
}

type itemReply struct {
	*factory.Item
	Files []string `json:"files"`
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	it, err := s.F.Store.Get(r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	var files []string
	entries, _ := os.ReadDir(s.F.Store.ItemDir(it.ID))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			files = append(files, e.Name())
		}
	}
	reply(w, itemReply{it, files})
}

func (s *Server) artifact(w http.ResponseWriter, r *http.Request) {
	text, err := s.F.Store.ReadArtifact(r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		fail(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, text)
}

func (s *Server) itemAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Note string `json:"note"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
	}
	var it *factory.Item
	var err error
	switch r.PathValue("action") {
	case "approve":
		it, err = s.F.Decide(id, true, in.Note)
	case "reject":
		it, err = s.F.Decide(id, false, in.Note)
	case "retry":
		it, err = s.F.Retry(id)
	case "cancel":
		it, err = s.F.Cancel(id)
	default:
		fail(w, http.StatusNotFound, errors.New("unknown action"))
		return
	}
	if errors.Is(err, factory.ErrNotFound) {
		fail(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	reply(w, it)
}

func (s *Server) line(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("action") {
	case "stop":
		s.F.Stop("stopped from the control panel")
	case "start":
		s.F.Start()
	default:
		fail(w, http.StatusNotFound, errors.New("unknown action"))
		return
	}
	stopped, why := s.F.Line()
	reply(w, map[string]any{"stopped": stopped, "why": why})
}

// editConfig applies f to the config file's JSON, validates the result,
// writes it and hands it to the foreman. Nothing is written if it fails.
func (s *Server) editConfig(f func(raw map[string]json.RawMessage) error) (*config.Config, error) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	_, path := s.F.Config()
	if path == "" {
		return nil, errors.New("this factory was started without a config file, so it cannot be edited here")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if err := f(raw); err != nil {
		return nil, err
	}
	out, err := models.MarshalConfig(raw)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Parse(out, dirOf(path))
	if err != nil {
		return nil, err
	}
	if cfg.Factory == nil {
		return nil, errors.New("the factory blueprint cannot be removed while the panel runs")
	}
	if err := models.WriteFileAtomic(path, out); err != nil {
		return nil, err
	}
	return cfg, s.F.SetConfig(cfg)
}

func (s *Server) putFactory(w http.ResponseWriter, r *http.Request) {
	var bp config.Factory
	if err := decode(r, &bp); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	s.respondConfig(w, func(raw map[string]json.RawMessage) error {
		b, err := json.Marshal(bp)
		raw["factory"] = b
		return err
	})
}

func (s *Server) putAgent(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var spec config.AgentSpec
	if err := decode(r, &spec); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if name == "" || strings.ContainsAny(name, " /\\") {
		fail(w, http.StatusBadRequest, errors.New("agent names may not contain spaces or slashes"))
		return
	}
	s.respondConfig(w, func(raw map[string]json.RawMessage) error {
		agents := map[string]json.RawMessage{}
		if err := json.Unmarshal(raw["agents"], &agents); err != nil {
			return err
		}
		if old, ok := agents[name]; ok {
			// The panel never sees header values; keep the stored ones
			// when the edit sends the "(set)" placeholders back.
			var prev config.AgentSpec
			_ = json.Unmarshal(old, &prev)
			for k, v := range spec.Headers {
				if v == "(set)" {
					spec.Headers[k] = prev.Headers[k]
				}
			}
		}
		b, err := json.Marshal(spec)
		agents[name] = b
		raw["agents"], _ = json.Marshal(agents)
		return err
	})
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	s.respondConfig(w, func(raw map[string]json.RawMessage) error {
		agents := map[string]json.RawMessage{}
		if err := json.Unmarshal(raw["agents"], &agents); err != nil {
			return err
		}
		if _, ok := agents[name]; !ok {
			return fmt.Errorf("no agent named %s", name)
		}
		delete(agents, name)
		raw["agents"], _ = json.Marshal(agents)
		return nil
	})
}

func (s *Server) putRoles(w http.ResponseWriter, r *http.Request) {
	var roles config.Roles
	if err := decode(r, &roles); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	s.respondConfig(w, func(raw map[string]json.RawMessage) error {
		b, err := json.Marshal(roles)
		raw["roles"] = b
		return err
	})
}

func (s *Server) respondConfig(w http.ResponseWriter, f func(map[string]json.RawMessage) error) {
	cfg, err := s.editConfig(f)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	reply(w, map[string]any{"factory": cfg.Factory, "agents": agentViews(cfg), "roles": cfg.Roles})
}

type hardwareReply struct {
	Hardware    models.Hardware `json:"hardware"`
	Description string          `json:"description"`
	Plan        *models.Plan    `json:"plan,omitempty"`
	PlanError   string          `json:"plan_error,omitempty"`
	Catalog     []models.Model  `json:"catalog"`
}

func (s *Server) detect(ctx context.Context) models.Hardware {
	if s.Detect != nil {
		return s.Detect(ctx)
	}
	return models.Detect(ctx, nil)
}

func (s *Server) hardware(w http.ResponseWriter, r *http.Request) {
	hw := s.detect(r.Context())
	q := r.URL.Query()
	out := hardwareReply{Hardware: hw, Description: hw.Describe(), Catalog: models.Catalog}
	p, err := models.Choose(hw, models.Options{Backend: q.Get("backend"), Small: q.Get("small"), Big: q.Get("big"), Host: q.Get("host")})
	if err != nil {
		out.PlanError = err.Error()
	} else {
		out.Plan = &p
	}
	reply(w, out)
}

// setup writes the serving files and merges the plan's agents into the
// config. It does not start any server: the reply lists the commands.
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var o models.Options
	if err := decode(r, &o); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	p, err := models.Choose(s.detect(r.Context()), o)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	s.cfgMu.Lock()
	_, path := s.F.Config()
	wrote, err := models.Apply(p, s.F.Repo, path, nil, false)
	s.cfgMu.Unlock()
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := config.Load(path)
	if err == nil {
		err = s.F.SetConfig(cfg)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	reply(w, map[string]any{"plan": p, "wrote": wrote})
}
