// Package notes reads Markdown the way Obsidian does: YAML frontmatter
// properties, #tags, [[wikilinks]] and relative Markdown links. The panel
// uses it to draw the notes graph and to list a file's backlinks.
package notes

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

// Note is what one Markdown file says about itself and where it points.
type Note struct {
	Path       string            `json:"path"`
	Title      string            `json:"title"`
	Properties map[string]string `json:"properties,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
	Links      []string          `json:"links,omitempty"` // raw targets, as written
}

var (
	fenceRE  = regexp.MustCompile("(?s)(^|\n)(```|~~~).*?(\n(```|~~~)|$)")
	inlineRE = regexp.MustCompile("`[^`\n]*`")
	wikiRE   = regexp.MustCompile(`!?\[\[([^\]|#^\n]+)(?:[#^][^\]|\n]*)?(?:\|[^\]\n]*)?\]\]`)
	mdLinkRE = regexp.MustCompile(`!?\[[^\]\n]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	tagRE    = regexp.MustCompile(`(?:^|\s)#([A-Za-z][\w/-]*)`)
	headRE   = regexp.MustCompile(`(?m)^#\s+(.+)$`)
)

// links lists a note body's link targets once each, in order: wikilinks,
// then relative Markdown links (no web links, anchors or query strings).
func links(clean string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.TrimSpace(strings.TrimSuffix(t, `\`))
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for _, m := range wikiRE.FindAllStringSubmatch(clean, -1) {
		add(m[1])
	}
	for _, m := range mdLinkRE.FindAllStringSubmatch(clean, -1) {
		u := m[1]
		if strings.Contains(u, "://") || strings.HasPrefix(u, "#") || strings.HasPrefix(u, "mailto:") {
			continue
		}
		if i := strings.IndexAny(u, "#?"); i >= 0 {
			u = u[:i]
		}
		add(u)
	}
	return out
}

// Parse reads one note. p is its path relative to the vault or repo root.
func Parse(p, text string) Note {
	n := Note{Path: p}
	body := text
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			n.Properties, n.Tags = frontmatter(text[4 : 4+end])
			body = text[4+end+4:]
		}
	}
	clean := inlineRE.ReplaceAllString(fenceRE.ReplaceAllString(body, "\n"), "")
	n.Links = links(clean)
	tags := map[string]bool{}
	for _, t := range n.Tags {
		tags[t] = true
	}
	for _, m := range tagRE.FindAllStringSubmatch(clean, -1) {
		if !tags[m[1]] {
			tags[m[1]] = true
			n.Tags = append(n.Tags, m[1])
		}
	}
	if t := n.Properties["title"]; t != "" {
		n.Title = t
	} else if m := headRE.FindStringSubmatch(clean); m != nil {
		n.Title = strings.TrimSpace(m[1])
	} else {
		n.Title = strings.TrimSuffix(path.Base(p), path.Ext(p))
	}
	return n
}

// frontmatter reads the simple YAML Obsidian writes: key: value lines and
// tags as a [list], a "- item" list, or a single word.
func frontmatter(src string) (map[string]string, []string) {
	props := map[string]string{}
	var tags []string
	var listKey string
	for _, line := range strings.Split(src, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "- ") && listKey != "" {
			v := unquote(strings.TrimSpace(t[2:]))
			if listKey == "tags" {
				tags = append(tags, strings.TrimPrefix(v, "#"))
			}
			props[listKey] = strings.TrimPrefix(props[listKey]+", "+v, ", ")
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		listKey = ""
		if v == "" {
			listKey = k
			continue
		}
		if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
			var items []string
			for _, x := range strings.Split(v[1:len(v)-1], ",") {
				if x = unquote(strings.TrimSpace(x)); x != "" {
					items = append(items, x)
				}
			}
			if k == "tags" {
				for _, x := range items {
					tags = append(tags, strings.TrimPrefix(x, "#"))
				}
			}
			v = strings.Join(items, ", ")
		} else if k == "tags" {
			tags = append(tags, strings.TrimPrefix(unquote(v), "#"))
		}
		props[k] = unquote(v)
	}
	return props, tags
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
	}
	return s
}

// Index resolves link targets to note paths the way Obsidian does: an
// exact path (with or without .md) first, then a path relative to the
// linking note, then the shortest path whose file name matches.
type Index struct {
	paths  map[string]bool
	byName map[string][]string
}

// NewIndex indexes a set of file paths (any type; links can point at
// images and code too).
func NewIndex(paths []string) *Index {
	ix := &Index{paths: map[string]bool{}, byName: map[string][]string{}}
	for _, p := range paths {
		ix.paths[p] = true
		base := strings.ToLower(path.Base(p))
		ix.byName[base] = append(ix.byName[base], p)
		if strings.HasSuffix(base, ".md") {
			stem := strings.TrimSuffix(base, ".md")
			ix.byName[stem] = append(ix.byName[stem], p)
		}
	}
	for k := range ix.byName {
		sort.Slice(ix.byName[k], func(i, j int) bool {
			a, b := ix.byName[k][i], ix.byName[k][j]
			if len(a) != len(b) {
				return len(a) < len(b)
			}
			return a < b
		})
	}
	return ix
}

// Resolve returns the path a link from note `from` points at, or "".
func (ix *Index) Resolve(from, target string) string {
	t := strings.TrimPrefix(strings.TrimSpace(target), "/")
	if t == "" {
		return ""
	}
	try := func(p string) string {
		p = path.Clean(p)
		if strings.HasPrefix(p, "../") || p == ".." {
			return ""
		}
		for _, c := range []string{p, p + ".md"} {
			if ix.paths[c] {
				return c
			}
		}
		return ""
	}
	if r := try(t); r != "" {
		return r
	}
	if r := try(path.Join(path.Dir(from), t)); r != "" {
		return r
	}
	if list := ix.byName[strings.ToLower(path.Base(t))]; len(list) > 0 {
		return list[0]
	}
	return ""
}
