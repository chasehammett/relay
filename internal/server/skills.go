package server

// The Skills page: the bundled packs, and skills found on disk.

import (
	"errors"
	"net/http"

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
