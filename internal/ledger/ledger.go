// Package ledger records every agent call so you can see, from your own runs,
// which agent actually costs less per passing task.
package ledger

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one agent call. RunID, TraceID and SpanID join it to the run's
// events and to its invoke_agent span in the trace.
type Entry struct {
	Time       time.Time `json:"time"`
	RunID      string    `json:"run_id,omitempty"`
	TraceID    string    `json:"trace_id,omitempty"`
	SpanID     string    `json:"span_id,omitempty"`
	Role       string    `json:"role"`
	Agent      string    `json:"agent"`
	Task       string    `json:"task,omitempty"`
	Attempt    int       `json:"attempt,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	InTokens   int64     `json:"in_tokens"`
	OutTokens  int64     `json:"out_tokens"`
	CostUSD    float64   `json:"cost_usd"`
	OK         bool      `json:"ok"`
	Note       string    `json:"note,omitempty"`
}

type Ledger struct {
	mu      sync.Mutex
	f       *os.File
	entries []Entry
}

// Open appends to the ledger at path, first loading any entries already in
// it, so a resumed run's totals and budget include the earlier spend.
func Open(path string) (*Ledger, error) {
	l := &Ledger{}
	if data, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			var e Entry
			if strings.TrimSpace(line) != "" && json.Unmarshal([]byte(line), &e) == nil {
				l.entries = append(l.entries, e)
			}
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	l.f = f
	return l, nil
}

func (l *Ledger) Add(e Entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	l.entries = append(l.entries, e)
	if l.f != nil {
		b, _ := json.Marshal(e)
		_, _ = l.f.Write(append(b, '\n'))
	}
}

func (l *Ledger) Total() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	var t float64
	for _, e := range l.entries {
		t += e.CostUSD
	}
	return t
}

func (l *Ledger) Close() error {
	if l.f == nil {
		return nil
	}
	return l.f.Close()
}

// Summary groups calls by agent and role.
func (l *Ledger) Summary() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	type agg struct {
		calls, ok int
		in, out   int64
		cost      float64
		dur       time.Duration
	}
	m := map[string]*agg{}
	for _, e := range l.entries {
		k := e.Agent + " (" + e.Role + ")"
		a := m[k]
		if a == nil {
			a = &agg{}
			m[k] = a
		}
		a.calls++
		if e.OK {
			a.ok++
		}
		a.in += e.InTokens
		a.out += e.OutTokens
		a.cost += e.CostUSD
		a.dur += time.Duration(e.DurationMS) * time.Millisecond
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	var total float64
	for _, k := range keys {
		a := m[k]
		total += a.cost
		fmt.Fprintf(&b, "  %-28s calls %-3d ok %-3d tokens %d/%d  $%.4f  %s\n",
			k, a.calls, a.ok, a.in, a.out, a.cost, a.dur.Round(time.Second))
	}
	fmt.Fprintf(&b, "  total metered cost: $%.4f (CLI agents count only with output claude-json)\n", total)
	return b.String()
}
