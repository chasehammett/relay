package config

// The blueprint is a graph: stations are nodes, the line's order gives the
// forward edges and on_fail gives the rework edges back. This file checks
// that graph for shapes that run but do not do what was meant, and draws
// it as Mermaid or Graphviz.

import (
	"fmt"
	"strings"
)

// End is the To of the edge from the last station: the item ships. It is
// empty so it cannot collide with a station's name (stations are often
// called "ship").
const End = ""

// Edge is one transition between stations. Kind is "pass" (forward, To is
// End after the last station) or "rework" (on_fail).
type Edge struct {
	From, To, Kind string
	Limit          int // rework edges: how many times it may be taken
}

// Edges lists the blueprint's transitions.
func (f *Factory) Edges() []Edge {
	var out []Edge
	for i, s := range f.Stages {
		next := End
		if i+1 < len(f.Stages) {
			next = f.Stages[i+1].Name
		}
		out = append(out, Edge{From: s.Name, To: next, Kind: "pass"})
		if s.OnFail != "" {
			out = append(out, Edge{From: s.Name, To: s.OnFail, Kind: "rework", Limit: s.Rework()})
		}
	}
	return out
}

// Lint reports blueprint shapes that are valid but probably a mistake. The
// config must already have passed Validate.
func (f *Factory) Lint() []string {
	var out []string
	builds := reworkBuilds(f.Stages)
	if !builds {
		out = append(out, "no relay stage: nothing on this line writes code, so every gate and review sees the starting commit")
	}
	for i, s := range f.Stages {
		out = append(out, f.lintStage(i, s, builds)...)
	}
	return out
}

// lintStage checks one station; builds says whether the line has a relay
// stage at all.
func (f *Factory) lintStage(i int, s Stage, builds bool) []string {
	var out []string
	where := s.Name
	if w := lintRework(s); w != "" {
		out = append(out, where+": "+w)
	}
	// A station after a build judges code; sending its failures back
	// past no build means the same code is judged again. Stations
	// before any build judge documents, and reworking those is fine.
	if s.OnFail != "" && s.Kind != StageRelay && reworkBuilds(f.Stages[:i]) {
		if j := f.Index(s.OnFail); j >= 0 && !reworkBuilds(f.Stages[j:i+1]) {
			out = append(out, fmt.Sprintf("%s: rework goes back to %s but no relay stage between them rebuilds the code, so the same code is judged again", where, s.OnFail))
		}
	}
	if i == 0 && s.Kind == StageGate && builds {
		out = append(out, where+": a gate first on the line checks the starting commit, before anything was built")
	}
	if len(s.Panel) > 0 && s.QuorumRule() == QuorumAny {
		out = append(out, where+": quorum any lets one lenient reviewer pass the item over the others")
	}
	return out
}

// lintRework checks a station's on_fail against whether it can fail.
func lintRework(s Stage) string {
	judges := s.Kind == StageGate || s.Kind == StagePublish || s.Kind == StageHuman || s.PassRule() == PassVerdict
	switch {
	case judges && s.OnFail == "" && s.Kind != StageHuman:
		return "can fail but has no on_fail, so one failure fails the item; send it back to the station that can fix it"
	case s.OnFail == s.Name && s.Kind != StageRelay:
		return "on_fail points at itself; a " + s.Kind + " station reruns the same check on the same code"
	case s.Kind == StageAgent && s.PassRule() == PassOutput && s.OnFail != "":
		return "on_fail is set but pass is output, so this station never fails; use pass verdict"
	}
	return ""
}

// reworkBuilds reports whether a run of stations contains a relay stage.
func reworkBuilds(stages []Stage) bool {
	for _, s := range stages {
		if s.Kind == StageRelay {
			return true
		}
	}
	return false
}

// stageLabel is a station's node text: name, kind and who works it.
func stageLabel(s Stage) string {
	var who string
	switch {
	case s.Kind == StageGate:
		who = s.Run
	case s.Kind == StagePublish:
		who = "open the change, wait for CI"
		if s.Merge {
			who += ", merge"
		}
	case len(s.Panel) > 0:
		who = "panel: " + strings.Join(s.Panel, ", ") + " (" + s.QuorumRule() + ")"
	case s.Agent != "" || len(s.Cascade) > 0:
		list := s.Cascade
		if s.Agent != "" {
			list = append([]string{s.Agent}, s.Cascade...)
		}
		who = strings.Join(list, " → ")
	}
	if who == "" {
		return s.Name + " (" + s.Kind + ")"
	}
	return s.Name + " (" + s.Kind + ")\\n" + who
}

func mermaidID(name string) string {
	return "s_" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
}

// Mermaid draws the blueprint as a Mermaid flowchart.
func (f *Factory) Mermaid() string {
	var b strings.Builder
	b.WriteString("flowchart LR\n")
	b.WriteString("  queue((queue))\n")
	for _, s := range f.Stages {
		label := strings.ReplaceAll(stageLabel(s), `"`, "'")
		label = strings.ReplaceAll(label, `\n`, "<br/>")
		open, end := "[", "]"
		switch s.Kind {
		case StageGate:
			open, end = "{{", "}}"
		case StageHuman:
			open, end = "[/", "/]"
		case StagePublish:
			open, end = "([", "])"
		case StageRelay:
			open, end = "[[", "]]"
		}
		fmt.Fprintf(&b, "  %s%s\"%s\"%s\n", mermaidID(s.Name), open, label, end)
	}
	b.WriteString("  shipped((shipped))\n")
	if len(f.Stages) > 0 {
		fmt.Fprintf(&b, "  queue --> %s\n", mermaidID(f.Stages[0].Name))
	}
	for _, e := range f.Edges() {
		to := "shipped"
		if e.To != End {
			to = mermaidID(e.To)
		}
		if e.Kind == "rework" {
			fmt.Fprintf(&b, "  %s -. \"fail ×%d\" .-> %s\n", mermaidID(e.From), e.Limit, to)
			continue
		}
		fmt.Fprintf(&b, "  %s --> %s\n", mermaidID(e.From), to)
	}
	return b.String()
}

// DOT draws the blueprint for Graphviz.
func (f *Factory) DOT() string {
	var b strings.Builder
	b.WriteString("digraph factory {\n  rankdir=LR;\n  node [shape=box, style=rounded, fontname=\"Helvetica\"];\n")
	b.WriteString("  queue [shape=circle];\n  \"(shipped)\" [shape=doublecircle];\n")
	shapes := map[string]string{StageGate: "hexagon", StageHuman: "parallelogram", StageRelay: "box3d", StageAgent: "box", StagePublish: "cds"}
	for _, s := range f.Stages {
		fmt.Fprintf(&b, "  %q [label=%q, shape=%s];\n", s.Name, strings.ReplaceAll(stageLabel(s), `\n`, "\n"), shapes[s.Kind])
	}
	if len(f.Stages) > 0 {
		fmt.Fprintf(&b, "  queue -> %q;\n", f.Stages[0].Name)
	}
	for _, e := range f.Edges() {
		if e.To == End {
			e.To = "(shipped)"
		}
		if e.Kind == "rework" {
			fmt.Fprintf(&b, "  %q -> %q [style=dashed, color=\"#d9534f\", label=\"fail ×%d\"];\n", e.From, e.To, e.Limit)
			continue
		}
		fmt.Fprintf(&b, "  %q -> %q;\n", e.From, e.To)
	}
	b.WriteString("}\n")
	return b.String()
}
