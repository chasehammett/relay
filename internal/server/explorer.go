package server

// The explorer pages: the repository's and the vault's files as a tree, one
// file's text, and graphs of the line, the notes and the code the line has
// touched. Only files git would show (tracked, or untracked and not
// ignored) are listed or served from the repository, so ignored secrets
// such as .env never leave the machine through the panel.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/notes"
	"github.com/chasehammett/relay/internal/workspace"
)

const (
	maxTreeFiles = 20000
	maxFileBytes = 512 << 10
	maxNotes     = 3000
)

// rootDir maps a root name to its directory and its file list.
func (s *Server) rootFiles(ctx context.Context, root string) (string, []string, error) {
	switch root {
	case "", "repo":
		all, err := workspace.Files(ctx, s.F.Repo)
		// .relay is relay's own working area (worktrees, the store); the
		// vault has its own root.
		files := all[:0]
		for _, f := range all {
			if f != ".relay" && !strings.HasPrefix(f, ".relay/") {
				files = append(files, f)
			}
		}
		return s.F.Repo, files, err
	case "vault":
		dir := s.F.VaultDir()
		var files []string
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return fs.SkipAll
				}
				return err
			}
			if d.Type().IsRegular() && !strings.HasSuffix(p, ".tmp") {
				rel, _ := filepath.Rel(dir, p)
				files = append(files, filepath.ToSlash(rel))
			}
			return nil
		})
		sort.Strings(files)
		return dir, files, err
	}
	return "", nil, fmt.Errorf("unknown root %q (want repo or vault)", root)
}

type treeReply struct {
	Root      string   `json:"root"`
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated,omitempty"`
}

// tree lists every file under a root; the panel builds the folders.
func (s *Server) tree(w http.ResponseWriter, r *http.Request) {
	root := r.URL.Query().Get("root")
	_, files, err := s.rootFiles(r.Context(), root)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out := treeReply{Root: root, Files: files}
	if len(files) > maxTreeFiles {
		out.Files, out.Truncated = files[:maxTreeFiles], true
	}
	if out.Files == nil {
		out.Files = []string{}
	}
	reply(w, out)
}

type fileReply struct {
	Path      string      `json:"path"`
	Size      int64       `json:"size"`
	Modified  time.Time   `json:"modified"`
	Binary    bool        `json:"binary,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
	Text      string      `json:"text,omitempty"`
	Note      *notes.Note `json:"note,omitempty"`
}

// openListed opens a file only if it is in the root's listing and, after
// symlinks are followed, still inside the root.
func (s *Server) openListed(ctx context.Context, root, rel string) (string, os.FileInfo, error) {
	dir, files, err := s.rootFiles(ctx, root)
	if err != nil {
		return "", nil, err
	}
	clean := path.Clean(strings.TrimPrefix(rel, "/"))
	listed := false
	for _, f := range files {
		if f == clean {
			listed = true
			break
		}
	}
	if !listed {
		return "", nil, fs.ErrNotExist
	}
	full, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(clean)))
	if err != nil {
		return "", nil, err
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	if r, err := filepath.Rel(base, full); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", nil, fs.ErrNotExist
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, fs.ErrNotExist
	}
	return full, info, nil
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	full, info, err := s.openListed(r.Context(), q.Get("root"), q.Get("path"))
	if err != nil {
		fail(w, http.StatusNotFound, errors.New("no such file (only files git shows are served)"))
		return
	}
	out := fileReply{Path: path.Clean(q.Get("path")), Size: info.Size(), Modified: info.ModTime()}
	f, err := os.Open(full)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, min(info.Size(), maxFileBytes))
	n, _ := f.Read(buf)
	buf = buf[:n]
	out.Truncated = info.Size() > maxFileBytes
	if isBinary(buf) {
		out.Binary = true
		reply(w, out)
		return
	}
	out.Text = string(buf)
	if strings.EqualFold(path.Ext(out.Path), ".md") {
		n := notes.Parse(out.Path, out.Text)
		out.Note = &n
	}
	reply(w, out)
}

func isBinary(b []byte) bool {
	head := b[:min(len(b), 8000)]
	for _, c := range head {
		if c == 0 {
			return true
		}
	}
	// A cut through a multibyte rune at the end is not binary.
	for len(head) > 0 && !utf8.Valid(head) {
		head = head[:len(head)-1]
		if len(b)-len(head) > 4 {
			return true
		}
	}
	return false
}

// GraphNode and GraphEdge are what the graph page draws.
type GraphNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Group string `json:"group"` // stage, agent, item, file, note, ghost, tag, folder
	Path  string `json:"path,omitempty"`
	Root  string `json:"root,omitempty"`
	Meta  string `json:"meta,omitempty"`
}

type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type graphReply struct {
	Kind      string      `json:"kind"`
	Nodes     []GraphNode `json:"nodes"`
	Edges     []GraphEdge `json:"edges"`
	Truncated bool        `json:"truncated,omitempty"`
}

type graphBuilder struct {
	nodes       map[string]int
	placeholder map[string]bool
	out         graphReply
}

// node adds a node once. A node first added as a link target (a
// placeholder) is replaced when the note itself is read.
func (g *graphBuilder) node(n GraphNode) { g.add(n, false) }

func (g *graphBuilder) target(n GraphNode) { g.add(n, true) }

func (g *graphBuilder) add(n GraphNode, placeholder bool) {
	if g.nodes == nil {
		g.nodes, g.placeholder = map[string]int{}, map[string]bool{}
	}
	if i, ok := g.nodes[n.ID]; ok {
		if g.placeholder[n.ID] && !placeholder {
			g.out.Nodes[i], g.placeholder[n.ID] = n, false
		}
		return
	}
	g.nodes[n.ID] = len(g.out.Nodes)
	g.placeholder[n.ID] = placeholder
	g.out.Nodes = append(g.out.Nodes, n)
}

// edge adds an edge. A note linking to itself is dropped; a station whose
// rework comes back to itself is a real loop and kept.
func (g *graphBuilder) edge(from, to, kind string) {
	if from != to || kind == "rework" {
		g.out.Edges = append(g.out.Edges, GraphEdge{from, to, kind})
	}
}

func (s *Server) graph(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	var g graphBuilder
	var err error
	switch kind {
	case "", "line":
		kind = "line"
		s.lineGraph(r.Context(), &g)
	case "notes":
		err = s.notesGraph(r.Context(), &g, r.URL.Query().Get("root"))
	default:
		err = fmt.Errorf("unknown graph %q (want line or notes)", kind)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	g.out.Kind = kind
	if g.out.Nodes == nil {
		g.out.Nodes = []GraphNode{}
	}
	if g.out.Edges == nil {
		g.out.Edges = []GraphEdge{}
	}
	reply(w, g.out)
}

// lineGraph is the factory as a graph: stations with their pass and rework
// edges, the agents that work them, the items and where they are, and the
// files each recent item changed, so items that touch the same code meet.
func (s *Server) lineGraph(ctx context.Context, g *graphBuilder) {
	cfg, _ := s.F.Config()
	bp := cfg.Factory
	for i, st := range bp.Stages {
		g.node(GraphNode{ID: "stage:" + st.Name, Label: fmt.Sprintf("%d %s", i+1, st.Name), Group: "stage", Meta: st.Kind})
	}
	g.node(GraphNode{ID: "end", Label: "shipped", Group: "stage", Meta: "end"})
	for _, e := range bp.Edges() {
		to := "stage:" + e.To
		if e.To == config.End {
			to = "end"
		}
		g.edge("stage:"+e.From, to, e.Kind)
	}
	for _, st := range bp.Stages {
		for _, a := range append(append([]string{st.Agent}, st.Cascade...), st.Panel...) {
			if a == "" {
				continue
			}
			spec := cfg.Agents[a]
			g.node(GraphNode{ID: "agent:" + a, Label: a, Group: "agent", Meta: strings.TrimSpace(spec.Type + " " + spec.ModelID)})
			g.edge("agent:"+a, "stage:"+st.Name, "works")
		}
	}
	items := s.F.Store.List()
	sort.Slice(items, func(i, j int) bool { return items[i].Updated.After(items[j].Updated) })
	for n, it := range items {
		if n >= 200 {
			g.out.Truncated = true
			break
		}
		g.node(GraphNode{ID: "item:" + it.ID, Label: it.Title, Group: "item", Meta: it.Status})
		at := "stage:" + it.Stage
		if it.Status == "done" {
			at = "end"
		}
		g.edge("item:"+it.ID, at, "at")
		if n < 60 {
			s.changedFiles(ctx, g, it.ID, it.Base, it.Branch)
		}
	}
}

// changedFiles links an item to the files its branch changed, so items that
// touch the same code meet in the graph.
func (s *Server) changedFiles(ctx context.Context, g *graphBuilder, id, base, branch string) {
	if branch == "" || base == "" {
		return
	}
	files, err := workspace.ChangedFiles(ctx, s.F.Repo, base, branch)
	if err != nil {
		return
	}
	for i, f := range files {
		if i >= 40 {
			break
		}
		g.node(GraphNode{ID: "file:" + f, Label: path.Base(f), Group: "file", Path: f, Root: "repo"})
		g.edge("item:"+id, "file:"+f, "changed")
	}
}

// notesGraph links Markdown notes by their wikilinks and Markdown links,
// with unresolved targets as ghost nodes, the way Obsidian's graph does.
func (s *Server) notesGraph(ctx context.Context, g *graphBuilder, root string) error {
	if root == "" {
		root = "vault"
	}
	dir, files, err := s.rootFiles(ctx, root)
	if err != nil {
		return err
	}
	ix := notes.NewIndex(files)
	count := 0
	for _, f := range files {
		if !strings.EqualFold(path.Ext(f), ".md") {
			continue
		}
		if count++; count > maxNotes {
			g.out.Truncated = true
			break
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil || len(b) > maxFileBytes {
			continue
		}
		n := notes.Parse(f, string(b))
		meta := n.Properties["status"]
		if meta == "" && len(n.Tags) > 0 {
			meta = "#" + n.Tags[0]
		}
		g.node(GraphNode{ID: "note:" + f, Label: n.Title, Group: noteGroup(n), Path: f, Root: root, Meta: meta})
		for _, l := range n.Links {
			if to := ix.Resolve(f, l); to != "" {
				grp := "note"
				if !strings.EqualFold(path.Ext(to), ".md") {
					grp = "file"
				}
				g.target(GraphNode{ID: "note:" + to, Label: strings.TrimSuffix(path.Base(to), ".md"), Group: grp, Path: to, Root: root})
				g.edge("note:"+f, "note:"+to, "link")
				continue
			}
			g.node(GraphNode{ID: "ghost:" + l, Label: l, Group: "ghost"})
			g.edge("note:"+f, "ghost:"+l, "link")
		}
	}
	return nil
}

// noteGroup colors vault notes by what they are, from their relay tags.
func noteGroup(n notes.Note) string {
	for _, t := range n.Tags {
		switch t {
		case "relay/item":
			return "item"
		case "relay/station":
			return "stage"
		case "relay/agent":
			return "agent"
		case "relay/visit":
			return "visit"
		case "relay/catalog":
			return "catalog"
		}
	}
	return "note"
}

// lessons lists what sent work back, newest first.
func (s *Server) lessons(w http.ResponseWriter, _ *http.Request) {
	all := s.F.Store.AllLessons()
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	if all == nil {
		reply(w, []any{})
		return
	}
	reply(w, all)
}
