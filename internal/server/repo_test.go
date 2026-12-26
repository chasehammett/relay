package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/forge"
)

func TestRepoPageQueuesIssuesOnce(t *testing.T) {
	_, f, _ := setup(t, "")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"number":1,"title":"One","html_url":"u1"},{"number":2,"title":"Two","html_url":"u2"}]`)
	}))
	defer host.Close()
	s := &Server{F: f, Forge: func(context.Context) (*forge.Client, error) {
		return &forge.Client{Kind: forge.GitHub, Host: "github.com", Project: "a/b", Base: host.URL, HTTP: host.Client()}, nil
	}}
	h := s.Handler()
	var v struct {
		Project  string
		SignedIn bool `json:"signed_in"`
		Issues   []forge.Issue
		Taken    map[string]string
	}
	call(t, h, "GET", "/api/forge", "", &v)
	if v.Project != "a/b" || v.SignedIn || len(v.Issues) != 2 {
		t.Fatalf("%+v", v)
	}
	var items []factory.Item
	if code := call(t, h, "POST", "/api/forge/import", `{"numbers":[2]}`, &items); code != 200 || len(items) != 1 || items[0].Title != "Two" {
		t.Fatalf("%d %+v", code, items)
	}
	if call(t, h, "POST", "/api/forge/import", `{"numbers":[2]}`, &items); len(items) != 0 {
		t.Fatalf("queued twice: %+v", items)
	}
	call(t, h, "GET", "/api/forge", "", &v)
	if v.Taken["u2"] == "" {
		t.Error("the page should know the issue is on the line")
	}
	if code := call(t, h, "POST", "/api/items/"+f.Store.List()[0].ID+"/change", "", nil); code != 502 {
		t.Errorf("an item with no code cannot open a change, got %d", code)
	}
}
