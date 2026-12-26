package server

// The Workflows page: ready-made stations for this repository, and its CI.

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/workflows"
)

type workflowsView struct {
	Stacks    []string             `json:"stacks"`
	Workflows []workflows.Workflow `json:"workflows"`
	Host      string               `json:"host"`    // github or gitlab
	CIPath    string               `json:"ci_path"` // the CI file there is, or the one to write
	HasCI     bool                 `json:"has_ci"`
	Hosted    string               `json:"hosted"`      // the CI file for the host's runners
	OwnRunner string               `json:"self_hosted"` // the CI file for your own runner
	Error     string               `json:"error,omitempty"`
}

func (s *Server) hostKind(r *http.Request) string {
	if c, err := s.forge(r.Context()); err == nil {
		return c.Kind
	}
	return forge.GitHub
}

func (s *Server) workflows(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.F.Config()
	st := workflows.Detect(s.F.Repo)
	v := workflowsView{Stacks: []string{}, Workflows: workflows.List(s.F.Repo, cfg.Factory), Host: s.hostKind(r)}
	for _, x := range st {
		v.Stacks = append(v.Stacks, x.Name)
	}
	if v.CIPath = workflows.HasCI(s.F.Repo, v.Host); v.CIPath != "" {
		v.HasCI = true
		reply(w, v)
		return
	}
	v.CIPath = workflows.CIPath(v.Host)
	var err error
	if v.Hosted, err = workflows.CIFile(st, v.Host, false); err != nil {
		v.Error = err.Error()
	}
	v.OwnRunner, _ = workflows.CIFile(st, v.Host, true)
	reply(w, v)
}

func (s *Server) addWorkflow(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          string  `json:"id"`
		MinCoverage float64 `json:"min_coverage"`
		Merge       bool    `json:"merge"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	cfg, _ := s.F.Config()
	for _, x := range workflows.List(s.F.Repo, cfg.Factory) {
		if x.ID != in.ID {
			continue
		}
		if x.Stage.MinCoverage > 0 && in.MinCoverage > 0 {
			x.Stage.MinCoverage = in.MinCoverage
		}
		x.Stage.Merge = in.Merge && x.Stage.Kind == config.StagePublish
		bp, err := workflows.Add(*cfg.Factory, x)
		if err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		s.respondConfig(w, func(raw map[string]json.RawMessage) error {
			b, err := json.Marshal(bp)
			raw["factory"] = b
			return err
		})
		return
	}
	fail(w, http.StatusNotFound, errors.New("no such workflow"))
}

func (s *Server) writeCI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SelfHosted bool `json:"self_hosted"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	host := s.hostKind(r)
	text, err := workflows.CIFile(workflows.Detect(s.F.Repo), host, in.SelfHosted)
	if err == nil {
		text, err = workflows.WriteCI(s.F.Repo, host, text)
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	reply(w, map[string]string{"path": text})
}
