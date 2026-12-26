package forge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/pipeline"
)

func TestParseRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/chasehammett/relay.git":        "github.com chasehammett/relay",
		"git@github.com:chasehammett/relay.git":            "github.com chasehammett/relay",
		"ssh://git@github.com/chasehammett/relay.git":      "github.com chasehammett/relay",
		"ssh://git@gitlab.example.com:2222/a/b/c.git":      "gitlab.example.com a/b/c",
		"git@gitlab.com:trunk/platforms/app.git":           "gitlab.com trunk/platforms/app",
		"https://oauth2:secret@gitlab.com/group/app.git\n": "gitlab.com group/app",
	} {
		h, p, err := ParseRemote(in)
		if err != nil || h+" "+p != want {
			t.Errorf("%q: %s %s %v", in, h, p, err)
		}
	}
	_, _, err := ParseRemote("https://user:hunter2@host-only")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("want an error without the password, got %v", err)
	}
	if _, _, err := ParseRemote("/local/path/repo"); err == nil {
		t.Error("a local path has no host")
	}
}

// A repository's remote is chosen by whoever wrote it, so the environment's
// token must not follow it to a host that only looks like GitLab.
func TestTokenStaysWithItsHost(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no gh or glab
	t.Setenv("GITLAB_TOKEN", "tok")
	t.Setenv("GITLAB_HOST", "")
	t.Setenv("CI_SERVER_URL", "")
	ctx := context.Background()
	for _, c := range []struct{ env, host, want string }{
		{"", "gitlab.com", "tok"}, {"", "gitlab.evil.example", ""},
		{"git.corp.example", "git.corp.example", "tok"}, {"git.corp.example", "gitlab.com", ""},
	} {
		t.Setenv("GITLAB_HOST", c.env)
		cl, err := newClient(ctx, c.host, "a/b")
		if err != nil || cl.Kind != GitLab || cl.Token != c.want {
			t.Errorf("GITLAB_HOST=%q host=%s: %+v %v, want token %q", c.env, c.host, cl, err, c.want)
		}
	}
	if _, err := newClient(ctx, "bitbucket.org", "a/b"); err == nil || !strings.Contains(err.Error(), "GITLAB_HOST") {
		t.Errorf("an unknown host should say how to name it: %v", err)
	}
}

func serve(t *testing.T, kind string, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{Kind: kind, Host: "host.example", Project: "acme/sub/app", Base: srv.URL, Token: "tok", HTTP: srv.Client()}
}

func TestGitHub(t *testing.T) {
	var got map[string]any
	c := serve(t, GitHub, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-GitHub-Api-Version") == "" {
			t.Errorf("headers %v", r.Header)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/sub/app/issues":
			if r.URL.Query().Get("labels") != "relay" || r.URL.Query().Get("state") != "open" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			io.WriteString(w, `[{"number":4,"title":"Slow search","body":"b","html_url":"u4","user":{"login":"ana"},"labels":[{"name":"relay"}]},
				{"number":5,"title":"a pull request","html_url":"u5","pull_request":{"url":"x"}}]`)
		case "POST /repos/acme/sub/app/pulls":
			json.NewDecoder(r.Body).Decode(&got)
			if got["head"] == "relay/dup" {
				w.WriteHeader(422)
				io.WriteString(w, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists"}]}`)
				return
			}
			io.WriteString(w, `{"html_url":"https://github.com/acme/app/pull/7"}`)
		}
	})
	ctx := context.Background()
	is, err := c.Issues(ctx, "relay")
	if err != nil || len(is) != 1 || is[0].Number != 4 || is[0].Author != "ana" || is[0].Labels[0] != "relay" {
		t.Fatalf("issues %+v %v: pull requests must be left out", is, err)
	}
	link, err := c.OpenChange(ctx, Change{Title: "t", Head: "relay/x", Base: "main", Draft: true})
	if err != nil || !strings.HasSuffix(link, "/pull/7") || got["draft"] != true {
		t.Fatalf("%s %v %v", link, err, got)
	}
	if _, err = c.OpenChange(ctx, Change{Head: "relay/dup"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("the host's reason should reach the user: %v", err)
	}
	c.Token = ""
	if _, err = c.OpenChange(ctx, Change{}); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("no token should say how to sign in: %v", err)
	}
}

func TestGitLab(t *testing.T) {
	var got map[string]any
	c := serve(t, GitLab, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /projects/acme%2Fsub%2Fapp":
			io.WriteString(w, `{"default_branch":"trunk"}`)
		case "GET /projects/acme%2Fsub%2Fapp/issues":
			if r.URL.Query().Get("state") != "opened" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			io.WriteString(w, `[{"iid":9,"title":"Broken login","description":"d","web_url":"u9","author":{"username":"kai"},"labels":["bug"]}]`)
		case "POST /projects/acme%2Fsub%2Fapp/merge_requests":
			json.NewDecoder(r.Body).Decode(&got)
			io.WriteString(w, `{"web_url":"https://gitlab.com/acme/sub/app/-/merge_requests/3"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.EscapedPath())
		}
	})
	ctx := context.Background()
	if b, err := c.DefaultBranch(ctx); err != nil || b != "trunk" {
		t.Fatalf("%s %v", b, err)
	}
	is, err := c.Issues(ctx, "")
	if err != nil || len(is) != 1 || is[0].Number != 9 || is[0].Author != "kai" || is[0].Labels[0] != "bug" {
		t.Fatalf("%+v %v", is, err)
	}
	link, err := c.OpenChange(ctx, Change{Title: "Fix login", Head: "relay/x", Base: "trunk", Draft: true})
	if err != nil || !strings.HasSuffix(link, "/merge_requests/3") || got["title"] != "Draft: Fix login" || got["source_branch"] != "relay/x" {
		t.Fatalf("%s %v %v", link, err, got)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func line(t *testing.T, intake *config.Intake) (*factory.Foreman, string) {
	t.Helper()
	origin, repo := t.TempDir(), t.TempDir()
	run(t, origin, "init", "-q", "--bare")
	run(t, repo, "init", "-q", "-b", "main")
	run(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	run(t, repo, "remote", "add", "origin", origin)
	store, err := factory.OpenStore(filepath.Join(repo, ".relay", "factory"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	cfg := &config.Config{Factory: &config.Factory{Intake: intake, Stages: []config.Stage{{Name: "approve", Kind: config.StageHuman}}}}
	f, err := factory.NewForeman(repo, cfg, "", store, func(c *config.Config) *config.Builder {
		return config.NewBuilder(context.Background(), c, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	return f, origin
}

func TestIssueToChange(t *testing.T) {
	f, origin := line(t, nil)
	issues := []Issue{{Number: 4, Title: "Slow search", Body: "It takes 9s.", URL: "u4"}}
	items, err := Import(f, issues)
	if err != nil || len(items) != 1 || items[0].Issue.Number != 4 || items[0].Base == "" {
		t.Fatalf("%+v %v", items, err)
	}
	if again, _ := Import(f, issues); len(again) != 0 {
		t.Fatalf("an issue must be queued once, got %d more", len(again))
	}
	id := items[0].ID
	var got map[string]any
	c := serve(t, GitHub, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"default_branch":"main"}`)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"html_url":"https://github.com/acme/app/pull/8"}`)
	})
	ctx := context.Background()
	if _, err := OpenItem(ctx, c, f, id); err == nil {
		t.Fatal("an item with no code has nothing to open")
	}
	run(t, f.Repo, "checkout", "-q", "-b", "work")
	os.WriteFile(filepath.Join(f.Repo, "a.txt"), []byte("a"), 0o644)
	run(t, f.Repo, "add", "a.txt")
	run(t, f.Repo, "commit", "-q", "-m", "a")
	now := time.Now()
	if _, err := f.Store.Update(id, func(x *factory.Item) error {
		x.Branch, x.Status = "work", factory.Done
		x.History = append(x.History, factory.Step{Stage: "review", Visit: 1, Agent: "big", Result: "pass", Started: now, Ended: now})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	link, err := OpenItem(ctx, c, f, id)
	if err != nil || !strings.HasSuffix(link, "/pull/8") {
		t.Fatalf("%s %v", link, err)
	}
	body, _ := got["body"].(string)
	if got["draft"] != false || got["head"] != "relay/"+id || !strings.Contains(body, "Closes #4") || !strings.Contains(body, "| review | 1 | big | pass |") {
		t.Errorf("change %v", got)
	}
	if want := run(t, f.Repo, "rev-parse", "work"); run(t, origin, "rev-parse", "relay/"+id) != want {
		t.Error("the item's branch did not reach the remote")
	}
	it, _ := f.Store.Get(id)
	if it.Change != link {
		t.Errorf("the item should remember its change, has %q", it.Change)
	}
}

func TestWatchQueuesLabelledIssues(t *testing.T) {
	f, _ := line(t, &config.Intake{Label: "relay"})
	c := serve(t, GitLab, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("labels") != "relay" {
			t.Errorf("only labelled issues may be taken: %s", r.URL.RawQuery)
		}
		io.WriteString(w, `[{"iid":2,"title":"Take me","web_url":"u2"}]`)
	})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Watch(ctx, f, func(context.Context) (*Client, error) { return c, nil }, 5*time.Millisecond)
		close(done)
	}()
	for i := 0; i < 400 && len(f.Store.List()) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	<-done
	if l := f.Store.List(); len(l) != 1 || l[0].Title != "Take me" {
		t.Fatalf("got %d items", len(l))
	}
}

func TestRunBody(t *testing.T) {
	rep := &pipeline.Report{RunID: "r9", Goal: "add rate limiting to /login\n\nwith tests", Rounds: 2, Passed: false,
		Verdict:  pipeline.Verdict{Summary: "limit missing on retry path", Issues: []pipeline.Issue{{Title: "cover the retry path"}}},
		Outcomes: []pipeline.Outcome{{Task: pipeline.Task{ID: "t1", Title: "add | limiter"}, Round: 1, Status: "merged", Attempts: 2, Agent: "ergo"}},
		CostUSD:  0.42}
	b := RunBody(rep)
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
	if RunTitle(rep) != "add rate limiting to /login" {
		t.Errorf("title %q", RunTitle(rep))
	}
}
