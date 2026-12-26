package factory

// The vault is the line written out as an ICM workspace (Interpretable
// Context Methodology: folder structure as agent architecture): plain
// Markdown in numbered folders, a catalog file at each level, and the root
// AGENTS.md as the entry point. A person can open it in Obsidian (the
// properties and [[wikilinks]] light up its graph view), and an agent with
// no memory of the run can walk it cold: open AGENTS.md, follow the
// catalogs, read any item's documents in the order they were made.
//
// It is a mirror. The store under .relay/factory stays the source of
// truth; the vault is rewritten from it and safe to delete.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/config"
)

// VaultDir is where the line's vault lives: <repo>/.relay/vault.
func (f *Foreman) VaultDir() string { return filepath.Join(filepath.Dir(f.Store.Dir), "vault") }

// stageNote is a station's note name: its place on the line and its name,
// so the folder lists in walking order.
func stageNote(bp *config.Factory, name string) string {
	if i := bp.Index(name); i >= 0 {
		return fmt.Sprintf("%02d-%s", i+1, name)
	}
	return name
}

func agentNote(name string) string { return "agent-" + safeName(name) }

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|#^[]`, r) {
			return '-'
		}
		return r
	}, s)
}

// visitNote is one stage visit's note, numbered by its place in the
// item's history.
func visitNote(i int, s Step) string {
	return fmt.Sprintf("%02d-%s-%d", i+1, safeName(s.Stage), s.Visit)
}

func writeNote(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == body {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// yamlStr quotes a value for frontmatter.
func yamlStr(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ").Replace(s) + `"`
}

// WriteVault rewrites the whole vault: the entry, the line, the agents,
// every item, and the lessons.
func (f *Foreman) WriteVault() error {
	f.vaultMu.Lock()
	defer f.vaultMu.Unlock()
	cfg := f.config()
	dir := f.VaultDir()
	if err := f.writeVaultLine(cfg, dir); err != nil {
		return err
	}
	for _, it := range f.Store.List() {
		if err := f.writeItemNotes(cfg.Factory, dir, it); err != nil {
			return err
		}
	}
	if err := f.writeItemsCatalog(cfg.Factory, dir); err != nil {
		return err
	}
	return f.writeLessonsNote(dir)
}

// vaultItem refreshes one item's notes and the catalogs that list it.
// Errors are logged, never fatal: the vault is a mirror.
func (f *Foreman) vaultItem(it *Item) {
	if it == nil {
		return
	}
	f.vaultMu.Lock()
	defer f.vaultMu.Unlock()
	bp := f.config().Factory
	dir := f.VaultDir()
	for _, err := range []error{f.writeItemNotes(bp, dir, it), f.writeItemsCatalog(bp, dir), f.writeLessonsNote(dir)} {
		if err != nil {
			f.logf("vault: %v", err)
			return
		}
	}
}

func (f *Foreman) writeVaultLine(cfg *config.Config, dir string) error {
	bp := cfg.Factory
	var entry strings.Builder
	entry.WriteString(`# Software factory

This folder is the line written out as plain Markdown: an ICM workspace. It
mirrors relay's store under .relay/factory, is rewritten as work moves, and is
safe to delete. Open it in Obsidian to browse it as a graph.

## Walk it

1. [[line]]: the stations in order, what each one does and who works it.
2. [[items]]: every work item and where it is. Each item's folder holds its
   documents in the order they were made, numbered.
3. [[agents]]: the models doing the work.
4. [[LESSONS]]: why work was sent back, which stations read before they start.

Rules for an agent reading this cold: the numbered files in an item's folder
are a sequence, each one the input to the next. A station's note says what it
checks; an item's note says where it is now. Do not edit files here; relay
rewrites them. Change the line in relay.json instead.
`)
	if err := writeNote(filepath.Join(dir, "AGENTS.md"), entry.String()); err != nil {
		return err
	}

	var line strings.Builder
	line.WriteString("---\ntags: [relay/catalog]\n---\n# The line\n\nBack to [[AGENTS]].\n\n")
	for i, s := range bp.Stages {
		fmt.Fprintf(&line, "%d. [[%s]] (%s)\n", i+1, stageNote(bp, s.Name), s.Kind)
	}
	line.WriteString("\n```mermaid\n" + bp.Mermaid() + "```\n")
	if lint := bp.Lint(); len(lint) > 0 {
		line.WriteString("\n## Warnings\n\n")
		for _, w := range lint {
			line.WriteString("- " + w + "\n")
		}
	}
	if err := writeNote(filepath.Join(dir, "line", "line.md"), line.String()); err != nil {
		return err
	}
	agents := map[string][]string{}
	for i, s := range bp.Stages {
		if err := writeNote(filepath.Join(dir, "line", stageNote(bp, s.Name)+".md"), stageBody(bp, i, s)); err != nil {
			return err
		}
		for _, a := range append(append([]string{s.Agent}, s.Cascade...), s.Panel...) {
			if a != "" {
				agents[a] = append(agents[a], s.Name)
			}
		}
	}
	return writeAgentNotes(cfg, dir, agents)
}

func stageBody(bp *config.Factory, i int, s config.Stage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntags: [relay/station, kind/%s]\nkind: %s\nposition: %d\n", s.Kind, s.Kind, i+1)
	if s.Playbook != "" {
		fmt.Fprintf(&b, "playbook: %s\n", yamlStr(s.Playbook))
	}
	fmt.Fprintf(&b, "pass: %s\n---\n# %s\n\n", s.PassRule(), s.Name)
	fmt.Fprintf(&b, "Station %d of %d on the [[line]]. Kind: **%s**.\n\n", i+1, len(bp.Stages), s.Kind)
	switch {
	case s.Kind == config.StageGate:
		fmt.Fprintf(&b, "Runs `%s` on the item's branch; exit 0 passes.\n\n", s.Run)
	case len(s.Panel) > 0:
		var names []string
		for _, a := range s.Panel {
			names = append(names, "[["+agentNote(a)+"]]")
		}
		fmt.Fprintf(&b, "A panel of %s reviews at once; quorum **%s**.\n\n", strings.Join(names, ", "), s.QuorumRule())
	case s.Kind == config.StagePublish:
		b.WriteString("Opens a pull or merge request and waits for CI.")
		if s.Merge {
			b.WriteString(" Merges once CI passes.")
		}
		b.WriteString("\n\n")
	case s.Kind == config.StageHuman:
		b.WriteString("Waits for an operator to approve or reject.\n\n")
	default:
		for v := 0; v < 3; v++ {
			a := s.AgentFor(v)
			if a == "" {
				b.WriteString("Worked by roles.worker.\n\n")
				break
			}
			fmt.Fprintf(&b, "- Visit %d: [[%s]]\n", v+1, agentNote(a))
			if len(s.Cascade) == 0 || v >= len(s.Cascade) {
				break
			}
		}
		b.WriteString("\n")
	}
	if i+1 < len(bp.Stages) {
		fmt.Fprintf(&b, "On pass: [[%s]].\n", stageNote(bp, bp.Stages[i+1].Name))
	} else {
		b.WriteString("On pass: the item ships.\n")
	}
	if s.OnFail != "" {
		fmt.Fprintf(&b, "On fail: back to [[%s]], at most %d times.\n", stageNote(bp, s.OnFail), s.Rework())
	}
	return b.String()
}

func writeAgentNotes(cfg *config.Config, dir string, works map[string][]string) error {
	names := make([]string, 0, len(cfg.Agents))
	for n := range cfg.Agents {
		names = append(names, n)
	}
	sort.Strings(names)
	var cat strings.Builder
	cat.WriteString("---\ntags: [relay/catalog]\n---\n# Agents\n\nBack to [[AGENTS]].\n\n")
	for _, n := range names {
		a := cfg.Agents[n]
		fmt.Fprintf(&cat, "- [[%s]]: %s %s\n", agentNote(n), a.Type, a.ModelID)
		var b strings.Builder
		fmt.Fprintf(&b, "---\ntags: [relay/agent, type/%s]\ntype: %s\n", a.Type, a.Type)
		if a.ModelID != "" {
			fmt.Fprintf(&b, "model: %s\n", yamlStr(a.ModelID))
		}
		h := a.Harness
		if h == "" {
			h = "relay"
			if a.Type == "cli" {
				h = "cli"
			}
		}
		fmt.Fprintf(&b, "harness: %s\n---\n# %s\n\nPart of [[agents]].\n\n", h, n)
		if st := works[n]; len(st) > 0 {
			b.WriteString("Works these stations:\n\n")
			for _, s := range st {
				fmt.Fprintf(&b, "- [[%s]]\n", stageNote(cfg.Factory, s))
			}
		} else {
			b.WriteString("Not on the line; used by roles or the console.\n")
		}
		if err := writeNote(filepath.Join(dir, "agents", agentNote(n)+".md"), b.String()); err != nil {
			return err
		}
	}
	return writeNote(filepath.Join(dir, "agents", "agents.md"), cat.String())
}

func (f *Foreman) writeItemNotes(bp *config.Factory, dir string, it *Item) error {
	idir := filepath.Join(dir, "items", it.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntags: [relay/item, status/%s]\ntitle: %s\nstatus: %s\nstage: %s\ncost_usd: %.4f\ncreated: %s\nupdated: %s\n",
		it.Status, yamlStr(it.Title), it.Status, it.Stage, it.CostUSD, it.Created.Format(time.RFC3339), it.Updated.Format(time.RFC3339))
	if it.Branch != "" {
		fmt.Fprintf(&b, "branch: %s\n", yamlStr(it.Branch))
	}
	fmt.Fprintf(&b, "---\n# %s\n\nIn [[items]]. Now at [[%s]], %s.\n", it.Title, stageNote(bp, it.Stage), it.Status)
	if it.Reason != "" {
		fmt.Fprintf(&b, "\n> [!warning] %s\n", it.Reason)
	}
	if it.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", it.Description)
	}
	if it.Feedback != "" && it.Active() {
		fmt.Fprintf(&b, "\n> [!note] Rework feedback\n> %s\n", strings.ReplaceAll(truncate(it.Feedback, 2000), "\n", "\n> "))
	}
	b.WriteString("\n## Sequence\n\n")
	for i, s := range it.History {
		name := visitNote(i, s)
		res := s.Result
		if res == "" {
			res = "running"
		}
		fmt.Fprintf(&b, "%d. [[items/%s/%s|%s visit %d]]: %s", i+1, it.ID, name, s.Stage, s.Visit, res)
		if s.Summary != "" {
			fmt.Fprintf(&b, " — %s", firstLine(s.Summary))
		}
		b.WriteString("\n")
		if err := writeNote(filepath.Join(idir, name+".md"), f.visitBody(bp, it, i, s)); err != nil {
			return err
		}
	}
	return writeNote(filepath.Join(idir, it.ID+".md"), b.String())
}

func (f *Foreman) visitBody(bp *config.Factory, it *Item, i int, s Step) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\ntags: [relay/visit, result/%s]\nitem: %s\nstage: %s\nvisit: %d\n", nonEmptyStr(s.Result, "running"), it.ID, s.Stage, s.Visit)
	if s.Agent != "" {
		fmt.Fprintf(&b, "agent: %s\n", yamlStr(s.Agent))
	}
	if s.Harness != "" {
		fmt.Fprintf(&b, "harness: %s\n", s.Harness)
	}
	fmt.Fprintf(&b, "cost_usd: %.4f\ntokens: %d\nstarted: %s\n", s.CostUSD, s.Tokens, s.Started.Format(time.RFC3339))
	if !s.Ended.IsZero() {
		fmt.Fprintf(&b, "ended: %s\n", s.Ended.Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "---\n# %s, visit %d\n\nStep %d of [[%s]] at [[%s]]", s.Stage, s.Visit, i+1, it.ID, stageNote(bp, s.Stage))
	if s.Agent != "" && !strings.HasPrefix(s.Agent, "panel:") {
		fmt.Fprintf(&b, " by [[%s]]", agentNote(s.Agent))
	}
	b.WriteString(".\n")
	if i > 0 {
		fmt.Fprintf(&b, "Previous: [[items/%s/%s|%s]].\n", it.ID, visitNote(i-1, it.History[i-1]), it.History[i-1].Stage)
	}
	if s.Result != "" {
		fmt.Fprintf(&b, "\nResult: **%s**\n", s.Result)
	}
	if s.Artifact != "" {
		if text, err := f.Store.ReadArtifact(it.ID, s.Artifact); err == nil {
			fmt.Fprintf(&b, "\n---\n\n%s\n", strings.TrimSpace(text))
		}
	} else if s.Summary != "" {
		fmt.Fprintf(&b, "\n%s\n", s.Summary)
	}
	return b.String()
}

func nonEmptyStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (f *Foreman) writeItemsCatalog(bp *config.Factory, dir string) error {
	var b strings.Builder
	b.WriteString("---\ntags: [relay/catalog]\n---\n# Items\n\nBack to [[AGENTS]].\n\n| Item | Status | Station | Cost |\n|---|---|---|---|\n")
	for _, it := range f.Store.List() {
		fmt.Fprintf(&b, "| [[%s\\|%s]] | %s | [[%s]] | $%.2f |\n", it.ID, strings.ReplaceAll(it.Title, "|", "/"), it.Status, stageNote(bp, it.Stage), it.CostUSD)
	}
	return writeNote(filepath.Join(dir, "items", "items.md"), b.String())
}

func (f *Foreman) writeLessonsNote(dir string) error {
	all := f.Store.AllLessons()
	var b strings.Builder
	b.WriteString("---\ntags: [relay/catalog]\n---\n# Lessons\n\nWhy work was sent back, newest first. Back to [[AGENTS]].\n\n")
	if len(all) == 0 {
		b.WriteString("Nothing has been sent back yet.\n")
	}
	bp := f.config().Factory
	for i := len(all) - 1; i >= 0 && i >= len(all)-100; i-- {
		l := all[i]
		fmt.Fprintf(&b, "### [[%s]] → [[%s]] on [[%s]]\n\n", stageNote(bp, l.From), stageNote(bp, l.To), l.Item)
		for _, p := range l.Points {
			fmt.Fprintf(&b, "- %s\n", p)
		}
		b.WriteString("\n")
	}
	return writeNote(filepath.Join(dir, "LESSONS.md"), b.String())
}
