package view

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/ledger"
	"github.com/chasehammett/relay/internal/pipeline"
)

// Page is everything the template needs.
type Page struct {
	Report    pipeline.Report
	Duration  time.Duration
	Rows      []Row
	Agents    []AgentCost
	TotalCost float64
	Ticks     []Tick
}

// Row is one line of the timeline: planning, a task, or a verification.
type Row struct {
	Label  string
	Detail string
	Bars   []Bar
}

// Bar is one span on the timeline, positioned in percent of the run.
type Bar struct {
	Left, Width float64
	Kind        string // agent, gate-pass, gate-fail, phase
	Label       string
	Title       string // tooltip
}

// Tick is a time-axis label.
type Tick struct {
	Left  float64
	Label string
}

// AgentCost sums the ledger by agent.
type AgentCost struct {
	Agent           string
	Calls, Failures int
	In, Out         int64
	Cost            float64
	Time            time.Duration
}

// Load reads a run directory (.relay/runs/<run-id>).
func Load(runDir string) (*Page, error) {
	b, err := os.ReadFile(filepath.Join(runDir, "report.json"))
	if err != nil {
		return nil, fmt.Errorf("no report.json in %s: %w", runDir, err)
	}
	p := &Page{}
	if err := json.Unmarshal(b, &p.Report); err != nil {
		return nil, err
	}
	if f, err := os.Open(filepath.Join(runDir, "trace.jsonl")); err == nil {
		spans, perr := ParseTrace(f)
		_ = f.Close()
		if perr != nil && len(spans) == 0 {
			return nil, fmt.Errorf("trace.jsonl: %w", perr)
		}
		p.buildTimeline(spans)
	}
	p.loadLedger(filepath.Join(runDir, "ledger.jsonl"))
	return p, nil
}

func (p *Page) loadLedger(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	by := map[string]*AgentCost{}
	for _, line := range strings.Split(string(data), "\n") {
		var e ledger.Entry
		if strings.TrimSpace(line) == "" || json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		a := by[e.Agent]
		if a == nil {
			a = &AgentCost{Agent: e.Agent}
			by[e.Agent] = a
		}
		a.Calls++
		if !e.OK {
			a.Failures++
		}
		a.In += e.InTokens
		a.Out += e.OutTokens
		a.Cost += e.CostUSD
		a.Time += time.Duration(e.DurationMS) * time.Millisecond
		p.TotalCost += e.CostUSD
	}
	for _, a := range by {
		p.Agents = append(p.Agents, *a)
	}
	sort.Slice(p.Agents, func(i, j int) bool { return p.Agents[i].Agent < p.Agents[j].Agent })
}

// buildTimeline lays out planning, each task and each verification as a row,
// with their agent calls and gate runs as bars.
func (p *Page) buildTimeline(spans []Span) {
	if len(spans) == 0 {
		return
	}
	start, end := spans[0].Start, spans[0].End
	children := map[string][]Span{}
	for _, s := range spans {
		if s.Start.Before(start) {
			start = s.Start
		}
		if s.End.After(end) {
			end = s.End
		}
		children[s.Parent] = append(children[s.Parent], s)
	}
	total := max(end.Sub(start), time.Millisecond)
	p.Duration = total
	pos := func(s Span) (float64, float64) {
		left := 100 * float64(s.Start.Sub(start)) / float64(total)
		width := 100 * float64(s.End.Sub(s.Start)) / float64(total)
		return left, max(width, 0.4)
	}
	type timed struct {
		at  time.Time
		row Row
	}
	var rows []timed
	for _, s := range spans {
		row, ok := phaseRow(s)
		if !ok {
			continue
		}
		l, w := pos(s)
		row.Bars = append(row.Bars, Bar{Left: l, Width: w, Kind: "phase", Title: s.Name + " " + spanTime(s)})
		kids := children[s.ID]
		sort.Slice(kids, func(i, j int) bool { return kids[i].Start.Before(kids[j].Start) })
		for _, k := range kids {
			if b, ok := childBar(k); ok {
				b.Left, b.Width = pos(k)
				row.Bars = append(row.Bars, b)
			}
		}
		rows = append(rows, timed{s.Start, row})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].at.Before(rows[j].at) })
	for _, r := range rows {
		p.Rows = append(p.Rows, r.row)
	}
	for i := 0; i <= 4; i++ {
		p.Ticks = append(p.Ticks, Tick{Left: float64(i) * 25, Label: (total * time.Duration(i) / 4).Round(time.Millisecond).String()})
	}
}

func spanTime(s Span) string { return s.End.Sub(s.Start).Round(time.Millisecond).String() }

// phaseRow says whether a span starts a timeline row: planning, a task, or
// a verification.
func phaseRow(s Span) (Row, bool) {
	switch {
	case strings.HasPrefix(s.Name, "plan "):
		return Row{Label: "plan", Detail: strings.TrimPrefix(s.Name, "plan ")}, true
	case strings.HasPrefix(s.Name, "relay.task "):
		return Row{Label: strings.TrimPrefix(s.Name, "relay.task "), Detail: s.str("relay.status")}, true
	case s.Name == "relay.verify":
		return Row{Label: "verify", Detail: "merged result"}, true
	}
	return Row{}, false
}

// childBar turns an agent call or a gate run inside a phase into a bar.
func childBar(k Span) (Bar, bool) {
	b := Bar{Title: k.Name + " " + spanTime(k)}
	switch {
	case strings.HasPrefix(k.Name, "invoke_agent "):
		b.Kind, b.Label = "agent", strings.TrimPrefix(k.Name, "invoke_agent ")
		if fb := k.str("relay.fallback_for"); fb != "" {
			b.Title += " (fallback for " + fb + ")"
		}
		if k.Error {
			b.Kind = "agent-error"
		}
	case strings.HasPrefix(k.Name, "relay.gate "):
		b.Label = strings.TrimPrefix(k.Name, "relay.gate ")
		b.Kind = "gate-fail"
		if ok, has := k.boolean("relay.gate.passed"); has && ok {
			b.Kind = "gate-pass"
		}
	default:
		return Bar{}, false
	}
	return b, true
}
