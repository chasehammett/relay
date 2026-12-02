package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/pipeline"
)

func TestParseRemote(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/chasehammett/relay.git":   "chasehammett/relay",
		"https://github.com/chasehammett/relay":       "chasehammett/relay",
		"git@github.com:chasehammett/relay.git":       "chasehammett/relay",
		"ssh://git@github.com/chasehammett/relay.git": "chasehammett/relay",
		"https://ghe.example.com/team/svc.git":        "team/svc",
	} {
		o, r, err := ParseRemote(url)
		if err != nil || o+"/"+r != want {
			t.Errorf("%s: %s/%s %v", url, o, r, err)
		}
	}
	if _, _, err := ParseRemote("/local/path/repo"); err == nil {
		t.Error("a local path is not a GitHub remote")
	}
}

func TestClient(t *testing.T) {
	var got PullRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-GitHub-Api-Version") == "" ||
			r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("headers %v", r.Header)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/widgets":
			io.WriteString(w, `{"default_branch":"trunk"}`)
		case "POST /repos/acme/widgets/pulls":
			json.NewDecoder(r.Body).Decode(&got)
			if got.Head == "relay/dup" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for acme:relay/dup."}]}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"html_url":"https://github.com/acme/widgets/pull/7"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "tok", HTTP: srv.Client()}
	ctx := context.Background()
	if b, err := c.DefaultBranch(ctx, "acme", "widgets"); err != nil || b != "trunk" {
		t.Fatalf("%s %v", b, err)
	}
	url, err := c.CreatePR(ctx, "acme", "widgets", PullRequest{Title: "t", Head: "relay/x", Base: "trunk", Body: "b", Draft: true})
	if err != nil || url != "https://github.com/acme/widgets/pull/7" || !got.Draft || got.Base != "trunk" {
		t.Fatalf("%s %v %+v", url, err, got)
	}
	_, err = c.CreatePR(ctx, "acme", "widgets", PullRequest{Head: "relay/dup"})
	if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "422") {
		t.Fatalf("GitHub's reason should reach the user: %v", err)
	}
}

func TestBody(t *testing.T) {
	rep := &pipeline.Report{RunID: "r9", Goal: "add rate limiting to /login\n\nwith tests", Rounds: 2, Passed: false,
		Verdict:  pipeline.Verdict{Summary: "limit missing on retry path", Issues: []pipeline.Issue{{Title: "cover the retry path"}}},
		Outcomes: []pipeline.Outcome{{Task: pipeline.Task{ID: "t1", Title: "add | limiter"}, Round: 1, Status: "merged", Attempts: 2, Agent: "ergo"}},
		CostUSD:  0.42}
	b := Body(rep)
	for _, want := range []string{"## Goal", "did not pass", "limit missing on retry path", "cover the retry path",
		`t1: add \| limiter`, "$0.4200", "relay view r9"} {
		if !strings.Contains(b, want) {
			t.Errorf("body missing %q:\n%s", want, b)
		}
	}
	for _, banned := range []string{"Generated with", "Claude Code", "Co-Authored-By", "claude.ai"} {
		if strings.Contains(b, banned) {
			t.Errorf("body must not carry an AI footer (%q)", banned)
		}
	}
	if Title(rep) != "add rate limiting to /login" {
		t.Errorf("title %q", Title(rep))
	}
}
