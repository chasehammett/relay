package server

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Search finds notes by words, tags and path, shows the matching lines, and
// never reads an ignored file or one a symlink points outside the repo.
func TestSearchAndTags(t *testing.T) {
	ts, f, _ := setup(t, "")
	repo := f.Repo
	os.MkdirAll(filepath.Join(repo, "docs"), 0o755)
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".env"), []byte("TOKEN=redirect-secret"), 0o644)
	os.WriteFile(filepath.Join(repo, "docs", "login.md"), []byte("---\ntags: [relay/item, bug]\n---\n# Login\nFix the redirect loop.\nThe Redirect happens twice.\nunrelated\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "docs", "csv.md"), []byte("# CSV\nExport rows. #bug\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main // redirect handler\n"), 0o644)
	outside := filepath.Join(t.TempDir(), "o.md")
	os.WriteFile(outside, []byte("redirect outside"), 0o644)
	os.Symlink(outside, filepath.Join(repo, "docs", "link.md"))

	search := func(q string) searchReply {
		var out searchReply
		if code := getJSON(t, ts.URL, "/api/search?root=repo&q="+url.QueryEscape(q), &out); code != 200 {
			t.Fatalf("%s: %d", q, code)
		}
		return out
	}
	r := search("redirect")
	paths := []string{}
	for _, h := range r.Hits {
		paths = append(paths, h.Path)
	}
	if got := strings.Join(paths, ","); got != "docs/login.md,main.go" {
		t.Fatalf("hits %s (notes first; no .env, no symlink out)", got)
	}
	login := r.Hits[0]
	if login.Title != "Login" || login.Count != 2 || login.Lines[0].Line != 5 || login.Lines[1].Text != "The Redirect happens twice." {
		t.Errorf("login hit: %+v", login)
	}
	if got := search("redirect twice").Hits; len(got) != 1 || got[0].Path != "docs/login.md" {
		t.Errorf("every term must appear: %+v", got)
	}
	if got := search("#bug").Hits; len(got) != 2 {
		t.Errorf("tag search: %+v", got)
	}
	if got := search("tag:relay").Hits; len(got) != 1 || got[0].Path != "docs/login.md" {
		t.Errorf("a parent tag matches its children: %+v", got)
	}
	if got := search("path:main redirect").Hits; len(got) != 1 || got[0].Path != "main.go" {
		t.Errorf("path filter: %+v", got)
	}
	if got := search("   ").Hits; len(got) != 0 {
		t.Errorf("empty query: %+v", got)
	}
	if code := getJSON(t, ts.URL, "/api/search?root=etc&q=x", nil); code != 400 {
		t.Errorf("unknown root: %d", code)
	}

	var tags []TagCount
	getJSON(t, ts.URL, "/api/tags?root=repo", &tags)
	if len(tags) != 2 || tags[0].Tag != "bug" || tags[0].Count != 2 || tags[1].Tag != "relay/item" {
		t.Errorf("tags: %+v", tags)
	}
}

func TestClipKeepsTheMatchAndWholeRunes(t *testing.T) {
	l := strings.Repeat("é", 100) + " needle " + strings.Repeat("ü", 100)
	c := clip(l, "needle", 60)
	if !strings.Contains(c, "needle") || !strings.HasPrefix(c, "…") || !strings.HasSuffix(c, "…") {
		t.Errorf("clip: %q", c)
	}
	for _, r := range c {
		if r == '\uFFFD' {
			t.Fatalf("clip cut a rune: %q", c)
		}
	}
	if clip("short", "x", 60) != "short" {
		t.Error("short lines stay whole")
	}
}
