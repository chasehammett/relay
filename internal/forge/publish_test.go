package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
)

// ready is an item with code on it, and a publisher for a fake host.
func ready(t *testing.T, kind string, h http.HandlerFunc) (*Publisher, *factory.Item, string) {
	t.Helper()
	f, _ := line(t, nil)
	it, err := f.Add("Feature", "")
	if err != nil {
		t.Fatal(err)
	}
	run(t, f.Repo, "checkout", "-q", "-b", "work")
	run(t, f.Repo, "commit", "-q", "--allow-empty", "-m", "a")
	it.Branch = "work"
	c := serve(t, kind, h)
	return &Publisher{Repo: f.Repo, Poll: time.Millisecond, Grace: 20 * time.Millisecond,
		Open: func(context.Context) (*Client, error) { return c, nil },
		Save: func(_, link string) error { it.Change = link; return nil }}, it, run(t, f.Repo, "rev-parse", "work")
}

func TestPublishMergesTheTestedCommitOnly(t *testing.T) {
	for _, kind := range []string{GitHub, GitLab} {
		var merged, checks string
		polls := 0
		p, it, sha := ready(t, kind, func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.EscapedPath()
			switch {
			case strings.HasSuffix(path, "/merge"):
				var in struct{ SHA string }
				_ = json.NewDecoder(r.Body).Decode(&in)
				merged = in.SHA
				io.WriteString(w, `{}`)
			case r.Method == http.MethodPost:
				io.WriteString(w, `{"html_url":"https://github.com/acme/app/pull/8","web_url":"https://gitlab.com/acme/app/-/merge_requests/8"}`)
			case strings.HasSuffix(path, "/check-runs"):
				polls++
				io.WriteString(w, checks)
			case strings.HasSuffix(path, "/status"):
				io.WriteString(w, `{"state":"pending","statuses":[]}`)
			case strings.HasSuffix(path, "/pipelines"):
				polls++
				io.WriteString(w, checks)
			default:
				io.WriteString(w, `{"default_branch":"main"}`)
			}
		})
		say := func(string) {}
		publish := func(merge bool) factory.PublishResult {
			t.Helper()
			r, err := p.Run(context.Background(), it, config.Stage{Merge: merge}, say)
			if err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			return r
		}
		// Nothing ran, or everything was skipped: open the change, never merge.
		for _, checks = range []string{map[string]string{GitHub: `{"check_runs":[]}`, GitLab: `[]`}[kind],
			map[string]string{GitHub: `{"check_runs":[{"status":"completed","conclusion":"skipped"}]}`, GitLab: `[{"id":1,"status":"skipped"}]`}[kind]} {
			if r := publish(true); !r.Passed || merged != "" || !strings.Contains(r.Summary, "No CI") {
				t.Fatalf("%s: merged %q without CI: %+v", kind, merged, r)
			}
		}
		checks = map[string]string{GitHub: `{"check_runs":[{"status":"completed","conclusion":"success"}]}`, GitLab: `[{"id":1,"status":"success"}]`}[kind]
		if r := publish(false); !r.Passed || merged != "" {
			t.Fatalf("%s: merging is off by default: %+v", kind, r)
		}
		polls = 0
		if r := publish(true); !r.Passed || merged != sha || polls < 2 {
			t.Fatalf("%s: merged %q after %d polls, want %s: %+v", kind, merged, polls, sha, r)
		}
	}
}

func TestPublishReportsTheFailingJob(t *testing.T) {
	for _, kind := range []string{GitHub, GitLab} {
		p, it, _ := ready(t, kind, func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.EscapedPath()
			switch {
			case strings.HasSuffix(path, "/logs"), strings.HasSuffix(path, "/trace"):
				io.WriteString(w, "\x1b[31mFAIL\x1b[0m TestLogin: want 200")
			case r.Method == http.MethodPost:
				io.WriteString(w, `{"html_url":"https://x/pull/8","web_url":"https://x/-/merge_requests/8"}`)
			case strings.HasSuffix(path, "/check-runs"):
				io.WriteString(w, `{"check_runs":[{"id":5,"name":"unit","status":"completed","conclusion":"failure","html_url":"https://ci/5"},{"name":"lint","status":"completed","conclusion":"success"}]}`)
			case strings.HasSuffix(path, "/pipelines"):
				io.WriteString(w, `[{"id":3,"status":"failed"}]`)
			case strings.HasSuffix(path, "/jobs"):
				io.WriteString(w, `[{"id":5,"name":"unit","status":"failed","web_url":"https://ci/5"},{"id":6,"name":"flaky","status":"failed","allow_failure":true}]`)
			default:
				io.WriteString(w, `{"default_branch":"main","statuses":[]}`)
			}
		})
		r, err := p.Run(context.Background(), it, config.Stage{Merge: true}, func(string) {})
		if err != nil || r.Passed || !strings.Contains(r.Summary, "unit failed: https://ci/5") || !strings.Contains(r.Summary, "FAIL TestLogin") || strings.Contains(r.Summary, "flaky") {
			t.Fatalf("%s: %+v %v", kind, r, err)
		}
	}
}

// GitHub hands job logs over with a redirect to storage; the token must not
// travel there.
func TestLogRedirectDropsTheToken(t *testing.T) {
	c := serve(t, GitHub, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "auth=%q", r.Header.Get("Authorization"))
	})
	b, code, _, err := c.raw(context.Background(), c.Base+"/log", "")
	if err != nil || code != 200 || string(b) != `auth=""` {
		t.Fatalf("%s %d %v", b, code, err)
	}
	hop := serve(t, GitHub, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, c.Base+"/log", http.StatusFound) })
	if _, code, next, err := hop.raw(context.Background(), hop.Base+"/x", "tok"); err != nil || code != 302 || next != c.Base+"/log" {
		t.Fatalf("a redirect must come back unfollowed: %d %s %v", code, next, err)
	}
}

func TestPublishLeavesCIChangesToYou(t *testing.T) {
	merged := false
	p, it, _ := ready(t, GitHub, func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.EscapedPath(); {
		case strings.HasSuffix(path, "/merge"):
			merged = true
		case strings.HasSuffix(path, "/check-runs"):
			io.WriteString(w, `{"check_runs":[{"status":"completed","conclusion":"success"}]}`)
		default:
			io.WriteString(w, `{"default_branch":"main","html_url":"https://x/pull/8"}`)
		}
	})
	if err := os.MkdirAll(filepath.Join(p.Repo, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Repo, ".github", "workflows", "ci.yml"), []byte("on: push"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, p.Repo, "add", ".github")
	run(t, p.Repo, "commit", "-q", "-m", "ci")
	r, err := p.Run(context.Background(), it, config.Stage{Merge: true}, func(string) {})
	if err != nil || !r.Passed || merged || !strings.Contains(r.Summary, ".github/workflows/ci.yml") {
		t.Fatalf("merged=%v %+v %v", merged, r, err)
	}
}
