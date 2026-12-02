// Package view renders a run as one self-contained HTML page: a timeline of
// every task, attempt and gate, the outcome of each task, what the
// resilience layer did, and what each agent cost. It reads the files every
// run already writes (report.json, ledger.jsonl, trace.jsonl) and needs no
// JavaScript or network access to display.
package view

import (
	"encoding/json"
	"errors"
	"io"
	"time"
)

// Span is one OpenTelemetry span from a run's trace.jsonl.
type Span struct {
	Name   string
	ID     string
	Parent string
	Start  time.Time
	End    time.Time
	Attrs  map[string]any
	Error  bool
}

// ParseTrace reads the JSON objects the OpenTelemetry stdout exporter writes.
// A resumed run appends to the same file, so there may be several workflows.
func ParseTrace(r io.Reader) ([]Span, error) {
	type wire struct {
		Name        string
		SpanContext struct{ SpanID string }
		Parent      struct{ SpanID string }
		StartTime   time.Time
		EndTime     time.Time
		Attributes  []struct {
			Key   string
			Value struct{ Value any }
		}
		Status struct{ Code string }
	}
	dec := json.NewDecoder(r)
	var out []Span
	for {
		var w wire
		err := dec.Decode(&w)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		s := Span{Name: w.Name, ID: w.SpanContext.SpanID, Parent: w.Parent.SpanID,
			Start: w.StartTime, End: w.EndTime, Attrs: map[string]any{}, Error: w.Status.Code == "Error"}
		for _, a := range w.Attributes {
			s.Attrs[a.Key] = a.Value.Value
		}
		out = append(out, s)
	}
}

func (s Span) str(key string) string {
	v, _ := s.Attrs[key].(string)
	return v
}

func (s Span) boolean(key string) (value, ok bool) {
	v, ok := s.Attrs[key].(bool)
	return v, ok
}
