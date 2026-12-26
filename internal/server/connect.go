package server

// The Skills and Repo pages: the skill library, and the repository's host
// (GitHub or GitLab), where issues come from and changes go.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/skills"
)

type skillView struct {
	skills.Skill
	Ref    string   `json:"ref"`
	UsedBy []string `json:"used_by"`
}

func (s *Server) allSkills() []skillView {
	cfg, _ := s.F.Config()
	used := map[string][]string{}
	for _, st := range cfg.Factory.Stages {
		for _, r := range append([]string{st.Playbook}, st.Skills...) {
			if r != "" {
				used[r] = append(used[r], st.Name)
			}
		}
	}
	out := []skillView{}
	for _, k := range skills.List(skills.Roots(cfg.Factory.PlaybooksDir, s.F.Repo)) {
		by := append([]string{}, used[k.Ref()]...)
		out = append(out, skillView{Skill: k, Ref: k.Ref(), UsedBy: by})
	}
	return out
}

func (s *Server) listSkills(w http.ResponseWriter, _ *http.Request) { reply(w, s.allSkills()) }

func (s *Server) getSkill(w http.ResponseWriter, r *http.Request) {
	for _, k := range s.allSkills() { // by listed path only, so no other file can be read
		if k.Path == r.URL.Query().Get("path") {
			reply(w, map[string]any{"skill": k, "text": k.Text()})
			return
		}
	}
	fail(w, http.StatusNotFound, errors.New("no such skill"))
}

func (s *Server) forge(ctx context.Context) (*forge.Client, error) {
	if s.Forge != nil {
		return s.Forge(ctx)
	}
	return forge.Open(ctx, s.F.Repo, "")
}

type forgeView struct {
	Kind       string            `json:"kind"`
	Host       string            `json:"host"`
	Project    string            `json:"project"`
	SignedIn   bool              `json:"signed_in"`
	Login      string            `json:"login"`       // how to sign in
	ChangeName string            `json:"change_name"` // pull request or merge request
	Issues     []forge.Issue     `json:"issues"`
	Taken      map[string]string `json:"taken"` // issue address -> item
	Intake     *config.Intake    `json:"intake,omitempty"`
	Error      string            `json:"error,omitempty"`
}

func (s *Server) forgeStatus(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.F.Config()
	v := forgeView{Issues: []forge.Issue{}, Taken: forge.Taken(s.F), Intake: cfg.Factory.Intake}
	c, err := s.forge(r.Context())
	if err != nil {
		v.Error = err.Error()
		reply(w, v)
		return
	}
	v.Kind, v.Host, v.Project, v.SignedIn, v.Login, v.ChangeName = c.Kind, c.Host, c.Project, c.Token != "", c.Login(), c.ChangeName()
	if is, err := c.Issues(r.Context(), ""); err != nil {
		v.Error = err.Error()
	} else {
		v.Issues = is
	}
	reply(w, v)
}

// forgeImport queues the issues the operator picked, read again from the
// host so the text is the issue's own.
func (s *Server) forgeImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Numbers []int `json:"numbers"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	c, err := s.forge(r.Context())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	all, err := c.Issues(r.Context(), "")
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	want := map[int]bool{}
	for _, n := range in.Numbers {
		want[n] = true
	}
	var pick []forge.Issue
	for _, is := range all {
		if want[is.Number] {
			pick = append(pick, is)
		}
	}
	if len(pick) == 0 {
		fail(w, http.StatusBadRequest, errors.New("none of those issues are open"))
		return
	}
	items, err := forge.Import(s.F, pick)
	if err != nil {
		fail(w, http.StatusInternalServerError, fmt.Errorf("queued %d, then: %w", len(items), err))
		return
	}
	reply(w, items)
}

func (s *Server) openChange(w http.ResponseWriter, r *http.Request) {
	c, err := s.forge(r.Context())
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	link, err := forge.OpenItem(r.Context(), c, s.F, r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	reply(w, map[string]string{"url": link})
}
