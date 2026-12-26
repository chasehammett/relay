package forge

// This file watches CI on a change and merges it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/workspace"
)

// CI states.
const (
	CINone    = "none" // nothing has run
	CIPending = "pending"
	CIPassed  = "passed"
	CIFailed  = "failed"
)

// Job is one failed CI job.
type Job struct{ Name, URL, Log string }

// Publisher runs publish stations.
type Publisher struct {
	Open func(context.Context) (*Client, error)
	Repo string
	Save func(id, url string) error
	// Poll is how often CI is checked, and Grace how long to wait for CI to
	// start before deciding the project has none.
	Poll, Grace time.Duration
}

// Connect gives a line its publisher.
func Connect(f *factory.Foreman) {
	p := &Publisher{Repo: f.Repo, Poll: 15 * time.Second, Grace: 90 * time.Second,
		Open: func(ctx context.Context) (*Client, error) { return Open(ctx, f.Repo, "") },
		Save: func(id, link string) error {
			_, err := f.Store.Update(id, func(x *factory.Item) error { x.Change = link; return nil })
			return err
		}}
	f.Publish = p.Run
}

// Run pushes the item, opens its change if there is none, waits for CI on
// that exact commit, and merges when the station asks for it. relay merges
// only after CI ran and passed.
func (p *Publisher) Run(ctx context.Context, it *factory.Item, st config.Stage, say func(string)) (factory.PublishResult, error) {
	var r factory.PublishResult
	if it.Branch == "" {
		return r, errors.New("this item has no code to publish")
	}
	c, err := p.Open(ctx)
	if err != nil {
		return r, err
	}
	if c.Token == "" {
		return r, fmt.Errorf("not signed in to %s. %s", c.Host, c.Login())
	}
	sha, err := workspace.Resolve(ctx, p.Repo, it.Branch)
	if err != nil {
		return r, err
	}
	head := "relay/" + it.ID
	if err := Push(ctx, p.Repo, "origin", sha, head); err != nil {
		return r, err
	}
	say("pushed " + head)
	if r.URL = it.Change; r.URL == "" {
		base, err := c.DefaultBranch(ctx)
		if err != nil {
			return r, err
		}
		if r.URL, err = c.OpenChange(ctx, Change{Title: it.Title, Body: Body(it), Head: head, Base: base}); err != nil {
			return r, err
		}
		if err := p.Save(it.ID, r.URL); err != nil {
			return r, err
		}
		say("opened " + r.URL)
	}
	state, failed, err := p.wait(ctx, c, sha, say)
	if err != nil {
		return r, err
	}
	switch state {
	case CIFailed:
		r.Summary = failure(failed)
		return r, nil
	case CINone:
		r.Passed, r.Summary = true, "The "+c.ChangeName()+" is open. No CI ran on it, so relay left merging to you."
		return r, nil
	}
	r.Passed, r.Summary = true, "CI passed. The "+c.ChangeName()+" is ready to merge."
	if !st.Merge {
		return r, nil
	}
	r.Summary = p.merge(ctx, c, it.Base, sha, r.URL)
	return r, nil
}

// merge merges a change that passed CI and says how it went. A change it
// cannot merge stays open; the work itself is still done.
func (p *Publisher) merge(ctx context.Context, c *Client, base, sha, link string) string {
	if touched := judges(ctx, p.Repo, base, sha); touched != "" {
		return "CI passed, but this change edits " + touched + ", which decides what passes. It is open for you to merge."
	}
	if err := c.Merge(ctx, link, sha); err != nil {
		return fmt.Sprintf("CI passed, but %s would not merge it: %v. It is open for you.", c.Host, err)
	}
	return "CI passed and the " + c.ChangeName() + " is merged."
}

// judges names a file the change edits that decides whether changes pass.
// relay does not merge those by itself: the work must not mark its own test.
func judges(ctx context.Context, repo, base, sha string) string {
	files, err := workspace.ChangedFiles(ctx, repo, base, sha)
	if err != nil {
		return "files relay could not list"
	}
	for _, f := range files {
		f = strings.Trim(f, `"`) // git quotes unusual names
		if strings.HasPrefix(f, ".github/") || strings.HasPrefix(f, ".gitlab") || f == "relay.json" {
			return f
		}
	}
	return ""
}

// wait polls CI until it is decided. A pass must be seen twice, since a
// second workflow can register just after the first one finishes. A few failed polls in a row are
// tolerated, since a long wait meets the odd network error.
func (p *Publisher) wait(ctx context.Context, c *Client, sha string, say func(string)) (string, []Job, error) {
	start, last, misses := time.Now(), "", 0
	for {
		state, failed, err := c.CI(ctx, sha)
		switch {
		case err != nil:
			if misses++; misses >= 5 || ctx.Err() != nil {
				return "", nil, fmt.Errorf("reading CI: %w", err)
			}
		case state == CIFailed || (state == CIPassed && last == CIPassed):
			return state, failed, nil
		case state == CINone && time.Since(start) >= p.Grace:
			return state, nil, nil
		default:
			misses = 0
			if state != last {
				say(map[string]string{CINone: "waiting for CI to start", CIPending: "CI is running", CIPassed: "CI passed; checking once more"}[state])
				last = state
			}
		}
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(p.Poll):
		}
	}
}

func failure(jobs []Job) string {
	var b strings.Builder
	b.WriteString("CI failed on this change.\n")
	for _, j := range jobs {
		fmt.Fprintf(&b, "\n- %s failed: %s\n", j.Name, j.URL)
		if j.Log != "" {
			fmt.Fprintf(&b, "\n```\n%s\n```\n", j.Log)
		}
	}
	return b.String()
}

// CI reads the state of every check on a commit, with the failed jobs.
func (c *Client) CI(ctx context.Context, sha string) (string, []Job, error) {
	if c.Kind == GitLab {
		return c.gitlabCI(ctx, sha)
	}
	var runs struct {
		Runs []struct {
			ID         int64
			Name       string
			Status     string
			Conclusion string
			HTMLURL    string `json:"html_url"`
		} `json:"check_runs"`
	}
	if err := c.do(ctx, http.MethodGet, c.path()+"/commits/"+sha+"/check-runs?per_page=100", nil, &runs); err != nil {
		return "", nil, err
	}
	var older struct { // checks reported the older way, by outside services
		Statuses []struct {
			Context, State string
			TargetURL      string `json:"target_url"`
		}
	}
	if err := c.do(ctx, http.MethodGet, c.path()+"/commits/"+sha+"/status", nil, &older); err != nil {
		return "", nil, err
	}
	var failed []Job
	pending, passed := false, 0
	for _, r := range runs.Runs {
		switch {
		case r.Status != "completed":
			pending = true
		case r.Conclusion == "success":
			passed++
		case r.Conclusion != "neutral" && r.Conclusion != "skipped":
			failed = append(failed, Job{Name: r.Name, URL: r.HTMLURL, Log: c.tail(ctx, fmt.Sprintf("%s/actions/jobs/%d/logs", c.path(), r.ID))})
		}
	}
	for _, s := range older.Statuses {
		switch s.State {
		case "pending":
			pending = true
		case "success":
			passed++
		case "failure", "error":
			failed = append(failed, Job{Name: s.Context, URL: s.TargetURL})
		}
	}
	return decide(passed, pending, failed), failed, nil
}

func (c *Client) gitlabCI(ctx context.Context, sha string) (string, []Job, error) {
	var pipes []struct {
		ID     int64
		Status string
	}
	if err := c.do(ctx, http.MethodGet, c.path()+"/pipelines?order_by=id&sort=desc&per_page=1&sha="+url.QueryEscape(sha), nil, &pipes); err != nil {
		return "", nil, err
	}
	if len(pipes) == 0 {
		return CINone, nil, nil
	}
	switch pipes[0].Status {
	case "success":
		return CIPassed, nil, nil
	case "skipped", "manual": // nothing ran, or it waits for a person
		return CINone, nil, nil
	case "failed", "canceled":
	default:
		return CIPending, nil, nil
	}
	var jobs []struct {
		ID     int64
		Name   string
		Status string
		WebURL string `json:"web_url"`
		Allow  bool   `json:"allow_failure"`
	}
	if err := c.do(ctx, http.MethodGet, fmt.Sprintf("%s/pipelines/%d/jobs?per_page=100", c.path(), pipes[0].ID), nil, &jobs); err != nil {
		return "", nil, err
	}
	var failed []Job
	for _, j := range jobs {
		if j.Status == "failed" && !j.Allow {
			failed = append(failed, Job{Name: j.Name, URL: j.WebURL, Log: c.tail(ctx, fmt.Sprintf("%s/jobs/%d/trace", c.path(), j.ID))})
		}
	}
	return CIFailed, failed, nil
}

// decide needs one check that really passed: a commit whose checks were all
// skipped has not been tested.
func decide(passed int, pending bool, failed []Job) string {
	switch {
	case pending: // wait for all of them, so one report names every failure
		return CIPending
	case len(failed) > 0:
		return CIFailed
	case passed == 0:
		return CINone
	}
	return CIPassed
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

// tail is the end of a job's log, or "" when it cannot be read. GitHub
// answers with a redirect to storage, which is followed without the token.
func (c *Client) tail(ctx context.Context, path string) string {
	b, code, next, err := c.raw(ctx, c.Base+path, c.Token)
	if err == nil && code/100 == 3 && strings.HasPrefix(next, "https://") {
		b, code, _, err = c.raw(ctx, next, "")
	}
	if err != nil || code != http.StatusOK {
		return ""
	}
	s := strings.TrimSpace(ansi.ReplaceAllString(string(b), ""))
	if len(s) > 3000 {
		s = "[...]\n" + s[len(s)-3000:]
	}
	return strings.ReplaceAll(s, "```", "'''")
}

func (c *Client) raw(ctx context.Context, link, token string) (body []byte, code int, next string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, 0, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h := *c.HTTP
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := h.Do(req)
	if err != nil {
		return nil, 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return body, resp.StatusCode, resp.Header.Get("Location"), err
}

var changeNumber = regexp.MustCompile(`/(\d+)/?$`)

// Merge merges a change, only if its head is still sha.
func (c *Client) Merge(ctx context.Context, link, sha string) error {
	m := changeNumber.FindStringSubmatch(link)
	if m == nil {
		return fmt.Errorf("cannot read a number from %s", link)
	}
	var out json.RawMessage
	if c.Kind == GitLab {
		return c.do(ctx, http.MethodPut, c.path()+"/merge_requests/"+m[1]+"/merge", map[string]any{"sha": sha}, &out)
	}
	return c.do(ctx, http.MethodPut, c.path()+"/pulls/"+m[1]+"/merge", map[string]any{"sha": sha}, &out)
}
