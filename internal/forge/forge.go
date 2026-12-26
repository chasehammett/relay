// Package forge talks to where a repository is hosted, GitHub or GitLab:
// it reads issues to queue as work items and opens pull or merge requests
// for finished ones. Which one, and which project, comes from the git
// remote. Tokens come from the environment or from the gh and glab tools,
// and are only ever sent to the host they belong to.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Kinds of host.
const (
	GitHub = "github"
	GitLab = "gitlab"
)

// ErrNoRemote means the repository has no remote to talk to.
var ErrNoRemote = errors.New("this repository has no git remote; add one with git remote add origin <url>")

// Client is one project on one host.
type Client struct {
	Kind    string // github or gitlab
	Host    string // github.com
	Project string // owner/repo, or group/subgroup/project
	Base    string // the API's root URL
	Token   string // empty: public projects can be read, nothing can be opened
	HTTP    *http.Client
}

// Issue is an open issue.
type Issue struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	URL    string   `json:"url"`
	Author string   `json:"author"`
	Labels []string `json:"labels"`
}

// Change is a pull or merge request to open.
type Change struct {
	Title, Body, Head, Base string
	Draft                   bool
}

var remoteRe = regexp.MustCompile(`^(?:https?://(?:[^/@]+@)?|ssh://(?:[^/@]+@)?|[\w.-]+@)([^/:]+)(?::\d+)?[/:](.+?)(?:\.git)?/?$`)

// ParseRemote splits a git remote URL (HTTPS, SSH or git@host:path) into its
// host and project path. GitLab projects may sit in nested groups.
func ParseRemote(remote string) (host, project string, err error) {
	m := remoteRe.FindStringSubmatch(strings.TrimSpace(remote))
	if m == nil || !strings.Contains(m[2], "/") {
		return "", "", fmt.Errorf("cannot read a host and project from the remote %q", redactURL(remote))
	}
	return strings.ToLower(m[1]), strings.Trim(m[2], "/"), nil
}

// redactURL drops a password or token written into a remote URL.
func redactURL(s string) string {
	if u, err := url.Parse(s); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return s
}

// Open finds the repository's host from its remote ("" means origin).
func Open(ctx context.Context, dir, remote string) (*Client, error) {
	if remote == "" {
		remote = "origin"
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "--", remote).Output()
	if err != nil {
		return nil, ErrNoRemote
	}
	host, project, err := ParseRemote(string(out))
	if err != nil {
		return nil, err
	}
	return newClient(ctx, host, project)
}

func newClient(ctx context.Context, host, project string) (*Client, error) {
	c := &Client{Host: host, Project: project, HTTP: &http.Client{Timeout: 30 * time.Second, CheckRedirect: sameHost}}
	ghAPI, glHost := os.Getenv("GITHUB_API_URL"), hostOf(first(os.Getenv("GITLAB_HOST"), os.Getenv("CI_SERVER_URL")))
	switch {
	case host == "github.com" || host == hostOf(os.Getenv("GITHUB_SERVER_URL")):
		c.Kind, c.Base = GitHub, first(ghAPI, "https://api.github.com")
		if host != "github.com" && ghAPI == "" {
			c.Base = "https://" + host + "/api/v3"
		}
		c.Token = first(os.Getenv("GITHUB_TOKEN"), os.Getenv("GH_TOKEN"), tool(ctx, "gh", "auth", "token", "--hostname", host))
	case host == "gitlab.com" || host == glHost || strings.HasPrefix(host, "gitlab."):
		c.Kind, c.Base = GitLab, "https://"+host+"/api/v4"
		// The environment's token goes only to gitlab.com or the host the
		// environment names, so a remote someone else chose cannot collect it.
		if host == glHost || (glHost == "" && host == "gitlab.com") {
			c.Token = first(os.Getenv("GITLAB_TOKEN"), os.Getenv("GL_TOKEN"))
		}
		if c.Token == "" {
			c.Token = tool(ctx, "glab", "config", "get", "token", "--host", host)
		}
	default:
		return nil, fmt.Errorf("%s is not a host relay knows; for a self-hosted GitLab set GITLAB_HOST=%s, for GitHub Enterprise set GITHUB_SERVER_URL", host, host)
	}
	c.Base = strings.TrimRight(c.Base, "/")
	return c, nil
}

// sameHost stops a redirect from carrying the token to another host.
func sameHost(r *http.Request, via []*http.Request) error {
	if len(via) > 5 || r.URL.Host != via[0].URL.Host {
		return http.ErrUseLastResponse
	}
	return nil
}

func hostOf(s string) string {
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return strings.ToLower(u.Hostname())
	}
	return strings.ToLower(s)
}

func first(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// tool asks a command-line tool the user is logged in to.
func tool(ctx context.Context, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ChangeName is what the host calls a change.
func (c *Client) ChangeName() string {
	if c.Kind == GitLab {
		return "merge request"
	}
	return "pull request"
}

// Login is how to connect when there is no token.
func (c *Client) Login() string {
	if c.Kind == GitLab {
		return "Run glab auth login, or set GITLAB_TOKEN (scope: api)"
	}
	return "Run gh auth login, or set GITHUB_TOKEN"
}

func (c *Client) path() string {
	if c.Kind == GitLab {
		return "/projects/" + url.PathEscape(c.Project)
	}
	return "/repos/" + c.Project
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "relay")
	if c.Kind == GitHub {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", c.Host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return c.problem(resp.StatusCode, b)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// problem turns an error reply into something to act on.
func (c *Client) problem(code int, b []byte) error {
	var r struct {
		Message any `json:"message"`
		Error   any `json:"error"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(b, &r)
	msg := fmt.Sprint(r.Message)
	if r.Message == nil {
		msg = fmt.Sprint(r.Error)
	}
	for _, e := range r.Errors {
		if e.Message != "" {
			msg += ": " + e.Message
		}
	}
	switch {
	case code == http.StatusUnauthorized:
		return fmt.Errorf("%s did not accept the token. %s", c.Host, c.Login())
	case code == http.StatusNotFound && c.Token == "":
		return fmt.Errorf("%s has no public project %s. If it is private: %s", c.Host, c.Project, c.Login())
	}
	return fmt.Errorf("%s answered %d: %s", c.Host, code, msg)
}

// DefaultBranch is the branch changes go to.
func (c *Client) DefaultBranch(ctx context.Context) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	err := c.do(ctx, http.MethodGet, c.path(), nil, &r)
	return r.DefaultBranch, err
}

// Issues lists open issues, newest first, at most 100. label may be empty.
func (c *Client) Issues(ctx context.Context, label string) ([]Issue, error) {
	q := url.Values{"per_page": {"100"}}
	if label != "" {
		q.Set("labels", label)
	}
	if c.Kind == GitLab {
		return c.gitlabIssues(ctx, q)
	}
	q.Set("state", "open")
	var rows []struct {
		Number  int
		Title   string
		Body    string
		HTMLURL string `json:"html_url"`
		User    struct{ Login string }
		Labels  []struct{ Name string }
		PR      json.RawMessage `json:"pull_request"`
	}
	if err := c.do(ctx, http.MethodGet, c.path()+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := []Issue{}
	for _, r := range rows {
		if len(r.PR) > 0 { // GitHub lists pull requests as issues too
			continue
		}
		is := Issue{Number: r.Number, Title: r.Title, Body: r.Body, URL: r.HTMLURL, Author: r.User.Login, Labels: []string{}}
		for _, l := range r.Labels {
			is.Labels = append(is.Labels, l.Name)
		}
		out = append(out, is)
	}
	return out, nil
}

func (c *Client) gitlabIssues(ctx context.Context, q url.Values) ([]Issue, error) {
	q.Set("state", "opened")
	var rows []struct {
		IID         int
		Title       string
		Description string
		WebURL      string `json:"web_url"`
		Author      struct{ Username string }
		Labels      []string
	}
	if err := c.do(ctx, http.MethodGet, c.path()+"/issues?"+q.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	out := []Issue{}
	for _, r := range rows {
		out = append(out, Issue{Number: r.IID, Title: r.Title, Body: r.Description, URL: r.WebURL, Author: r.Author.Username, Labels: append([]string{}, r.Labels...)})
	}
	return out, nil
}

// OpenChange opens a pull or merge request and returns its web address.
func (c *Client) OpenChange(ctx context.Context, ch Change) (string, error) {
	if c.Token == "" {
		return "", fmt.Errorf("not signed in to %s. %s", c.Host, c.Login())
	}
	if c.Kind == GitLab {
		title := ch.Title
		if ch.Draft {
			title = "Draft: " + title
		}
		var r struct {
			WebURL string `json:"web_url"`
		}
		err := c.do(ctx, http.MethodPost, c.path()+"/merge_requests", map[string]any{
			"title": title, "description": ch.Body, "source_branch": ch.Head, "target_branch": ch.Base}, &r)
		return r.WebURL, err
	}
	var r struct {
		HTMLURL string `json:"html_url"`
	}
	err := c.do(ctx, http.MethodPost, c.path()+"/pulls", map[string]any{
		"title": ch.Title, "body": ch.Body, "head": ch.Head, "base": ch.Base, "draft": ch.Draft}, &r)
	return r.HTMLURL, err
}

// Push sends a local branch or commit to a branch on the remote, with the
// git credentials the user already has.
func Push(ctx context.Context, dir, remote, from, to string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "push", "--", remote, from+":refs/heads/"+to)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git push to %s failed: %s", remote, strings.TrimSpace(string(out)))
	}
	return nil
}

// Ref is how the host writes an issue number.
func Ref(n int) string { return "#" + strconv.Itoa(n) }
