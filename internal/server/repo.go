package server

// The Repo page: the repository's host, where issues come from and changes go.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/forge"
)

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
