package server

// Search and tags for the Files page, like Obsidian's search and tags
// panes. Both read only what the explorer lists (files git shows, or the
// vault), and refuse anything a symlink points outside the root, so they
// can't reveal more than opening the files one by one would.

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/chasehammett/relay/internal/notes"
)

const (
	maxSearchFiles = 200 // files in one reply
	maxSearchLines = 5   // matching lines shown per file
	maxSearchScan  = 5000
)

// SearchLine is one matching line.
type SearchLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// SearchHit is one file that matches.
type SearchHit struct {
	Path  string       `json:"path"`
	Title string       `json:"title,omitempty"`
	Lines []SearchLine `json:"lines"`
	Count int          `json:"count"` // matching lines in the file
}

type searchReply struct {
	Query     string      `json:"query"`
	Hits      []SearchHit `json:"hits"`
	Truncated bool        `json:"truncated,omitempty"`
}

// query is a parsed search: plain terms (all must appear in the file),
// path: terms (in its path), tag: terms (on the note).
type query struct{ terms, paths, tags []string }

func parseQuery(q string) query {
	var out query
	for _, w := range strings.Fields(strings.ToLower(q)) {
		switch {
		case strings.HasPrefix(w, "path:") || strings.HasPrefix(w, "file:"):
			if v := w[strings.Index(w, ":")+1:]; v != "" {
				out.paths = append(out.paths, v)
			}
		case strings.HasPrefix(w, "tag:"):
			if v := strings.TrimPrefix(strings.TrimPrefix(w, "tag:"), "#"); v != "" {
				out.tags = append(out.tags, v)
			}
		case strings.HasPrefix(w, "#") && len(w) > 1:
			out.tags = append(out.tags, w[1:])
		default:
			out.terms = append(out.terms, w)
		}
	}
	return out
}

func (q query) empty() bool { return len(q.terms)+len(q.paths)+len(q.tags) == 0 }

// hasTag matches a tag and its children: #relay matches #relay/item.
func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		t = strings.ToLower(t)
		if t == want || strings.HasPrefix(t, want+"/") {
			return true
		}
	}
	return false
}

// readListed reads a listed file if it stays inside the root and is text.
func readListed(base, dir, rel string) ([]byte, bool) {
	full, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return nil, false
	}
	if r, err := filepath.Rel(base, full); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return nil, false
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return nil, false
	}
	b, err := os.ReadFile(full)
	if err != nil || isBinary(b) {
		return nil, false
	}
	return b, true
}

// match checks one file against the query.
func (q query) match(rel string, b []byte) (SearchHit, bool) {
	lp := strings.ToLower(rel)
	for _, p := range q.paths {
		if !strings.Contains(lp, p) {
			return SearchHit{}, false
		}
	}
	text := string(b)
	hit := SearchHit{Path: rel}
	isMD := strings.EqualFold(path.Ext(rel), ".md")
	if isMD {
		n := notes.Parse(rel, text)
		hit.Title = n.Title
		for _, t := range q.tags {
			if !hasTag(n.Tags, t) {
				return SearchHit{}, false
			}
		}
	} else if len(q.tags) > 0 {
		return SearchHit{}, false
	}
	lower := strings.ToLower(text)
	for _, t := range q.terms {
		if !strings.Contains(lower, t) && !strings.Contains(lp, t) {
			return SearchHit{}, false
		}
	}
	if len(q.terms) == 0 {
		return hit, true
	}
	for i, l := range strings.Split(text, "\n") {
		ll := strings.ToLower(l)
		for _, t := range q.terms {
			if strings.Contains(ll, t) {
				hit.Count++
				if len(hit.Lines) < maxSearchLines {
					hit.Lines = append(hit.Lines, SearchLine{Line: i + 1, Text: clip(strings.TrimSpace(l), t, 160)})
				}
				break
			}
		}
	}
	return hit, true
}

// clip shortens a long line around the first match.
func clip(l, term string, n int) string {
	if len(l) <= n {
		return l
	}
	i := strings.Index(strings.ToLower(l), term)
	start := max(0, i-n/3)
	end := min(len(l), start+n)
	for start > 0 && !isRuneStart(l[start]) {
		start--
	}
	for end < len(l) && !isRuneStart(l[end]) {
		end++
	}
	out := l[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(l) {
		out += "…"
	}
	return out
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

func (s *Server) runSearch(ctx context.Context, root, raw string) (searchReply, error) {
	out := searchReply{Query: raw, Hits: []SearchHit{}}
	q := parseQuery(raw)
	if q.empty() {
		return out, nil
	}
	dir, files, err := s.rootFiles(ctx, root)
	if err != nil {
		return out, err
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return out, nil // an empty vault
	}
	// Notes first, then the rest, like Obsidian lists notes.
	sort.SliceStable(files, func(i, j int) bool {
		return strings.EqualFold(path.Ext(files[i]), ".md") && !strings.EqualFold(path.Ext(files[j]), ".md")
	})
	for i, f := range files {
		if i >= maxSearchScan || ctx.Err() != nil {
			out.Truncated = true
			break
		}
		b, ok := readListed(base, dir, f)
		if !ok {
			continue
		}
		if hit, ok := q.match(f, b); ok {
			if len(out.Hits) == maxSearchFiles {
				out.Truncated = true
				break
			}
			out.Hits = append(out.Hits, hit)
		}
	}
	return out, nil
}

// search answers GET /api/search?root=vault&q=...
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out, err := s.runSearch(r.Context(), q.Get("root"), q.Get("q"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	reply(w, out)
}

// TagCount is one tag and the notes that carry it.
type TagCount struct {
	Tag   string   `json:"tag"`
	Count int      `json:"count"`
	Paths []string `json:"paths"`
}

// tags answers GET /api/tags?root=vault: every #tag with its notes, most
// used first, like Obsidian's tags pane.
func (s *Server) tags(w http.ResponseWriter, r *http.Request) {
	dir, files, err := s.rootFiles(r.Context(), r.URL.Query().Get("root"))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	by := map[string]*TagCount{}
	if base, err := filepath.EvalSymlinks(dir); err == nil {
		n := 0
		for _, f := range files {
			if !strings.EqualFold(path.Ext(f), ".md") {
				continue
			}
			if n++; n > maxNotes {
				break
			}
			b, ok := readListed(base, dir, f)
			if !ok {
				continue
			}
			for _, t := range notes.Parse(f, string(b)).Tags {
				tc := by[t]
				if tc == nil {
					tc = &TagCount{Tag: t}
					by[t] = tc
				}
				tc.Count++
				tc.Paths = append(tc.Paths, f)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]TagCount, 0, len(by))
	for _, tc := range by {
		out = append(out, *tc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Tag < out[j].Tag
	})
	reply(w, out)
}
