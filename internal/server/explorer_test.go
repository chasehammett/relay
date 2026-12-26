package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func getJSON(t *testing.T, base, path string, out any) int {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

// The explorer serves only what git shows: an ignored .env and anything
// outside the checkout stay private, through ../ or a symlink.
func TestExplorerServesOnlyWhatGitShows(t *testing.T) {
	ts, f, _ := setup(t, "")
	repo := f.Repo
	os.MkdirAll(filepath.Join(repo, "docs"), 0o755)
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".env\n"), 0o644)
	os.WriteFile(filepath.Join(repo, ".env"), []byte("SECRET=1"), 0o644)
	os.WriteFile(filepath.Join(repo, "docs", "a.md"), []byte("---\ntags: [x]\n---\n# A\nSee [[b]] and [[missing]].\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "docs", "b.md"), []byte("# B\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "blob.bin"), []byte{0, 1, 2, 3}, 0o644)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("private"), 0o644)
	os.Symlink(outside, filepath.Join(repo, "link.txt"))

	var tree treeReply
	if code := getJSON(t, ts.URL, "/api/tree?root=repo", &tree); code != 200 {
		t.Fatal(code)
	}
	all := strings.Join(tree.Files, ",")
	if !strings.Contains(all, "docs/a.md") || strings.Contains(all, ".env,") || strings.HasSuffix(all, ".env") {
		t.Errorf("tree: %v", tree.Files)
	}
	var file fileReply
	getJSON(t, ts.URL, "/api/file?root=repo&path=docs/a.md", &file)
	if file.Note == nil || file.Note.Title != "A" || strings.Join(file.Note.Links, ",") != "b,missing" || file.Note.Tags[0] != "x" {
		t.Errorf("note: %+v", file.Note)
	}
	for _, p := range []string{".env", "../" + filepath.Base(repo) + "/.env", "link.txt", "/etc/passwd", "docs/../.env"} {
		if code := getJSON(t, ts.URL, "/api/file?root=repo&path="+url.QueryEscape(p), nil); code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, code)
		}
	}
	file = fileReply{}
	getJSON(t, ts.URL, "/api/file?root=repo&path=blob.bin", &file)
	if !file.Binary || file.Text != "" {
		t.Errorf("binary files are flagged, not sent: %+v", file)
	}
	if code := getJSON(t, ts.URL, "/api/tree?root=etc", nil); code != http.StatusBadRequest {
		t.Errorf("unknown root: %d", code)
	}

	var g graphReply
	getJSON(t, ts.URL, "/api/graph?kind=notes&root=repo", &g)
	ids := map[string]string{}
	for _, n := range g.Nodes {
		ids[n.ID] = n.Group
	}
	if ids["note:docs/a.md"] != "note" || ids["note:docs/b.md"] != "note" || ids["ghost:missing"] != "ghost" {
		t.Errorf("notes graph nodes: %v", ids)
	}
	if len(g.Edges) != 2 {
		t.Errorf("edges: %+v", g.Edges)
	}
}

// The vault root lists the line's notes, and the line graph links stations,
// agents and items.
func TestVaultAndLineGraph(t *testing.T) {
	ts, f, _ := setup(t, "")
	it, err := f.Add("Explore", "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var tree treeReply
		getJSON(t, ts.URL, "/api/tree?root=vault", &tree)
		all := strings.Join(tree.Files, ",")
		if strings.Contains(all, "AGENTS.md") && strings.Contains(all, "items/"+it.ID+"/"+it.ID+".md") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("vault: %v", tree.Files)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var file fileReply
	getJSON(t, ts.URL, "/api/file?root=vault&path=AGENTS.md", &file)
	if !strings.Contains(file.Text, "[[line]]") {
		t.Errorf("AGENTS.md: %q", file.Text)
	}
	var g graphReply
	getJSON(t, ts.URL, "/api/graph?kind=line", &g)
	edges := map[string]bool{}
	for _, e := range g.Edges {
		edges[e.From+">"+e.To+":"+e.Kind] = true
	}
	for _, want := range []string{"stage:approve>stage:ship:pass", "stage:ship>end:pass", "stage:approve>stage:approve:rework", "item:" + it.ID + ">stage:approve:at"} {
		if !edges[want] {
			t.Errorf("line graph lacks %s: %v", want, edges)
		}
	}
	var notes graphReply
	getJSON(t, ts.URL, "/api/graph?kind=notes", &notes)
	groups := map[string]bool{}
	for _, n := range notes.Nodes {
		groups[n.Group] = true
	}
	if !groups["item"] || !groups["stage"] || !groups["catalog"] {
		t.Errorf("the vault graph colors notes by their relay tags: %v", groups)
	}
	var st map[string]any
	getJSON(t, ts.URL, "/api/state", &st)
	if !strings.Contains(st["mermaid"].(string), "flowchart LR") {
		t.Error("state should carry the blueprint as Mermaid")
	}
	if code := getJSON(t, ts.URL, "/api/graph?kind=code", nil); code != http.StatusBadRequest {
		t.Errorf("unknown graph kind: %d", code)
	}
}
