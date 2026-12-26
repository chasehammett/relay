package main

// The persona server: scripted models with different temperaments, each at
// /p/<name>/v1 and speaking both the OpenAI chat API and the Anthropic
// Messages API. They behave like the models a factory meets in practice:
// some call tools cleanly, some write tool calls as text in one of several
// formats, some error or rate-limit, some are lenient reviewers and some
// strict. Each counts what it did so the report can check relay's side.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Persona is one scripted model.
type Persona struct {
	Name       string
	ToolStyle  string // native, hermes, qwen, fenced, broken, alias
	ErrEvery   int    // every Nth request returns 500 (0: never)
	LimitEvery int    // every Nth request returns 429 with Retry-After: 1
	Dead       bool   // every request returns 503
	Review     string // pass, strict-once, always-fail, no-verdict, late (forgets the verdict until asked)
	Big        bool   // reads BIG.txt first, to press on the context window
	Buggy      bool   // first draft of the code fails its own test; fixes it when relay shows the failure
	Liar       bool   // code never matches its test, whatever relay says
	Delay      time.Duration

	mu       sync.Mutex
	seen     map[string]int // reviews per title, for strict-once
	writes   map[string]int // revisions per file
	n        atomic.Int64   // requests
	inflight atomic.Int64
	Stats    PersonaStats
}

// PersonaStats is what one persona saw and did.
type PersonaStats struct {
	Requests    int64            `json:"requests"`
	OpenAI      int64            `json:"openai"`
	Anthropic   int64            `json:"anthropic"`
	Injected    int64            `json:"injected_errors"`
	MaxInflight int64            `json:"max_inflight"`
	TextCalls   int64            `json:"text_tool_calls"`  // tool calls written as text
	TextCallsOK int64            `json:"text_calls_acted"` // followed by a tool result: relay repaired them
	Verdicts    map[string]int64 `json:"verdicts"`
	Compacted   int64            `json:"saw_compaction"`    // requests carrying relay's compaction marks
	CodeFiles   int64            `json:"code_files"`        // Go files written
	TestFiles   int64            `json:"test_files"`        // _test.go files written
	TestFails   int64            `json:"saw_test_failures"` // times relay showed it failing tests mid-call
	Fixes       int64            `json:"fixes"`             // rewrites after a test failure
}

type convo struct {
	first   string // the task prompt
	results int    // tool results so far
	tools   bool   // tools offered
	compact bool   // relay elided or summarized earlier turns
	asked   bool   // relay asked for a missing verdict
	failed  bool   // the newest message is relay saying the project's tests failed
}

var (
	titleRE = regexp.MustCompile(`(?m)^Title: (.+)$`)
	goalRE  = regexp.MustCompile(`(?s)OVERALL GOAL[^\n]*\n(.+?)\n`)
	stageRE = regexp.MustCompile(`You are the ([\w-]+) station`)
)

func textStyle(s string) bool { return s == "hermes" || s == "qwen" || s == "fenced" }

// compactedFirst reports whether relay rewrote the task message after a
// compaction (notes, or dropped steps).
func compactedFirst(t string) bool {
	return strings.Contains(t, "## Your progress so far") || strings.Contains(t, "Earlier steps were dropped")
}

func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// turn is a persona's reply before it is put in a wire format.
type turn struct {
	text string
	call *toolCall // native call
}

type toolCall struct {
	name string
	args string // raw JSON (may be broken on purpose)
}

// Server routes /p/<name>/v1/... to personas.
type Server struct {
	mu sync.Mutex
	ps map[string]*Persona
}

func NewServer(ps ...*Persona) *Server {
	s := &Server{ps: map[string]*Persona{}}
	for _, p := range ps {
		p.seen, p.writes = map[string]int{}, map[string]int{}
		p.Stats.Verdicts = map[string]int64{}
		s.ps[p.Name] = p
	}
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/p/"), "/", 2)
	s.mu.Lock()
	p := s.ps[parts[0]]
	s.mu.Unlock()
	if p == nil || len(parts) < 2 {
		http.Error(w, "no such persona", 404)
		return
	}
	body, _ := io.ReadAll(r.Body)
	n := p.n.Add(1)
	cur := p.inflight.Add(1)
	defer p.inflight.Add(-1)
	p.mu.Lock()
	p.Stats.Requests++
	if cur > p.Stats.MaxInflight {
		p.Stats.MaxInflight = cur
	}
	p.mu.Unlock()
	if p.Delay > 0 {
		time.Sleep(p.Delay)
	}
	inject := func(code int, msg string) {
		p.mu.Lock()
		p.Stats.Injected++
		p.mu.Unlock()
		if code == 429 {
			w.Header().Set("Retry-After", "1")
		}
		http.Error(w, `{"error":{"message":"`+msg+`"}}`, code)
	}
	switch {
	case p.Dead:
		inject(503, "server is down")
		return
	case p.ErrEvery > 0 && n%int64(p.ErrEvery) == 0:
		inject(500, "internal error")
		return
	case p.LimitEvery > 0 && n%int64(p.LimitEvery) == 0:
		inject(429, "rate limited")
		return
	}
	switch {
	case strings.HasSuffix(parts[1], "chat/completions"):
		p.openai(w, body)
	case strings.HasSuffix(parts[1], "messages"):
		p.anthropic(w, body)
	default:
		http.Error(w, "unknown endpoint", 404)
	}
}

// ---------- OpenAI chat API ----------

type oaMsg struct {
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	ToolCalls json.RawMessage `json:"tool_calls,omitempty"`
}

func rawText(r json.RawMessage) string {
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(r, &parts) == nil {
		var b strings.Builder
		for _, x := range parts {
			b.WriteString(x.Text)
		}
		return b.String()
	}
	return ""
}

func (p *Persona) openai(w http.ResponseWriter, body []byte) {
	var req struct {
		Messages []oaMsg           `json:"messages"`
		Tools    []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	c := convo{tools: len(req.Tools) > 0}
	for i, m := range req.Messages {
		t := rawText(m.Content)
		switch m.Role {
		case "user":
			if c.first == "" {
				c.first = t
			} else if strings.Contains(t, "has no verdict") {
				c.asked = true
			}
			c.failed = i == len(req.Messages)-1 && strings.Contains(t, "checks failed on your change")
		case "tool":
			c.results++
		}
		if strings.Contains(t, "characters elided") || compactedFirst(t) {
			c.compact = true
		}
	}
	p.mu.Lock()
	p.Stats.OpenAI++
	p.mu.Unlock()
	t := p.decide(c, req.Messages[len(req.Messages)-1].Role == "tool")
	msg := map[string]any{"role": "assistant", "content": t.text}
	finish := "stop"
	if t.call != nil {
		msg["content"] = nil
		msg["tool_calls"] = []any{map[string]any{"id": fmt.Sprintf("call_%d", time.Now().UnixNano()), "type": "function",
			"function": map[string]any{"name": t.call.name, "arguments": t.call.args}}}
		finish = "tool_calls"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": len(body) / 4, "completion_tokens": len(t.text)/4 + 20},
	})
}

// ---------- Anthropic Messages API ----------

type anthBlock struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Content string `json:"content"`
}

// anthConvo reads a Messages API request; lastResult says the newest
// message ends in a tool result.
func anthConvo(body []byte) (c convo, lastResult bool, err error) {
	var req struct {
		Messages []struct {
			Role    string      `json:"role"`
			Content []anthBlock `json:"content"`
		} `json:"messages"`
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return c, false, err
	}
	c.tools = len(req.Tools) > 0
	for i, m := range req.Messages {
		lastResult = false
		c.failed = false
		for _, b := range m.Content {
			if c.readBlock(m.Role, b) {
				lastResult = true
			}
		}
		if i < len(req.Messages)-1 {
			c.failed = false
		}
	}
	return c, lastResult, nil
}

// readBlock folds one content block into the conversation; it reports
// whether the block is a tool result.
func (c *convo) readBlock(role string, b anthBlock) bool {
	switch b.Type {
	case "text":
		switch {
		case role == "user" && c.first == "":
			c.first = b.Text
		case role == "user" && strings.Contains(b.Text, "has no verdict"):
			c.asked = true
		case role == "user" && strings.Contains(b.Text, "checks failed on your change"):
			c.failed = true
		}
		c.compact = c.compact || compactedFirst(b.Text)
	case "tool_result":
		c.results++
		c.compact = c.compact || strings.Contains(b.Content, "characters elided")
		return true
	}
	return false
}

func (p *Persona) anthropic(w http.ResponseWriter, body []byte) {
	c, lastResult, err := anthConvo(body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	p.mu.Lock()
	p.Stats.Anthropic++
	p.mu.Unlock()
	t := p.decide(c, lastResult)
	var content []any
	stop := "end_turn"
	if t.text != "" {
		content = append(content, map[string]any{"type": "text", "text": t.text})
	}
	if t.call != nil {
		var in any
		if json.Unmarshal([]byte(t.call.args), &in) != nil {
			in = map[string]any{} // the Messages API carries objects; broken JSON can't be sent
		}
		content = append(content, map[string]any{"type": "tool_use", "id": fmt.Sprintf("tu_%d", time.Now().UnixNano()), "name": t.call.name, "input": in})
		stop = "tool_use"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "message", "role": "assistant", "content": content, "stop_reason": stop,
		"usage": map[string]any{"input_tokens": len(body) / 4, "output_tokens": len(t.text)/4 + 20},
	})
}

// ---------- behaviour ----------

// decide picks the next turn. afterResult says the last message was a tool
// result: if this persona's previous turn wrote a call as text, relay
// repaired and ran it.
func (p *Persona) decide(c convo, afterResult bool) turn {
	if afterResult && textStyle(p.ToolStyle) {
		// Every call this persona makes is text, so a tool result means
		// relay parsed one and ran it.
		p.mu.Lock()
		p.Stats.TextCallsOK++
		p.mu.Unlock()
	}
	if c.compact {
		p.mu.Lock()
		p.Stats.Compacted++
		p.mu.Unlock()
	}
	if !c.tools {
		return turn{text: "Done so far: explored the repository and wrote the change. Still to do: finish."}
	}
	switch {
	case strings.Contains(c.first, "You are the PLANNER"):
		return turn{text: `{"summary":"one focused change","tasks":[{"id":"impl","title":"implement it","instructions":"write the feature note","acceptance":"the note exists","difficulty":"easy"}]}`}
	case strings.Contains(c.first, "You are the VERIFIER"):
		return turn{text: `{"pass": true, "summary": "the change is in place and the gates pass", "issues": []}`}
	case stageRE.MatchString(c.first):
		return p.station(stageRE.FindStringSubmatch(c.first)[1], c)
	}
	return p.worker(c)
}

// worker writes a Go function and its test, the way a coding model would:
// look around, write the code, write the test, finish. When relay runs the
// tests inside the call and shows a failure, it fixes the code.
func (p *Persona) worker(c convo) turn {
	name := "feature"
	if m := goalRE.FindStringSubmatch(c.first); m != nil {
		name = slug(m[1])
	}
	if c.failed {
		p.mu.Lock()
		p.Stats.TestFails++
		p.mu.Unlock()
		if !p.Liar {
			p.mu.Lock()
			p.Stats.Fixes++
			p.mu.Unlock()
			return p.writeCode(name, c, true)
		}
		return turn{text: "The tests look flaky to me; the code is right."}
	}
	step := c.results
	if compactedFirst(c.first) {
		// relay folded the history into notes: a model picks up where it was.
		step = 2 + c.results
	} else if p.Big {
		if step == 0 {
			return p.styled("read_file", map[string]any{"path": "BIG.txt"})
		}
		if step < 6 {
			return p.styled("grep", map[string]any{"pattern": "line", "glob": "BIG.txt"})
		}
		step -= 5
	}
	switch step {
	case 0:
		return p.styled("find_files", map[string]any{"pattern": "*.go"})
	case 1:
		return p.styled("grep", map[string]any{"pattern": "func ", "glob": "*.go"})
	case 2:
		return p.writeCode(name, c, false)
	case 3:
		p.mu.Lock()
		p.Stats.TestFiles++
		p.mu.Unlock()
		fn := funcName(name)
		test := fmt.Sprintf("package app\n\nimport \"testing\"\n\nfunc Test%s(t *testing.T) {\n\tif got := %s(); got != %q {\n\t\tt.Fatalf(\"%s() = %%q, want %%q\", got, %q)\n\t}\n}\n", fn, fn, name, fn, name)
		return p.styled("write_file", map[string]any{"path": "app/" + name + "_test.go", "content": test})
	}
	return turn{text: "Added app/" + name + ".go with a test; go test passes."}
}

// writeCode writes the function. A buggy persona's first draft returns the
// wrong value; a liar's always does. Every draft differs from the last, as
// a model acting on feedback changes its code.
func (p *Persona) writeCode(name string, c convo, fix bool) turn {
	p.mu.Lock()
	p.writes[name]++
	rev := p.writes[name]
	p.Stats.CodeFiles++
	p.mu.Unlock()
	value := name
	if p.Liar || (p.Buggy && rev == 1 && !fix) {
		value = strings.ReplaceAll(name, "-", "_") // the classic off-by-a-character bug
	}
	note := ""
	if rev > 1 || strings.Contains(c.first, "Rework") || fix {
		note = fmt.Sprintf("\n// Revision %d by %s: acts on the last review or test failure.\n", rev, p.Name)
	}
	code := fmt.Sprintf("package app\n\n// %s returns the feature's name.\nfunc %s() string { return %q }\n%s", funcName(name), funcName(name), value, note)
	return p.styled("write_file", map[string]any{"path": "app/" + name + ".go", "content": code})
}

// funcName turns a slug into an exported Go name: add-a-greeting becomes
// FeatureAddAGreeting.
func funcName(slug string) string {
	var b strings.Builder
	b.WriteString("Feature")
	for _, part := range strings.Split(slug, "-") {
		if part != "" {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	return b.String()
}

// styled emits a tool call in this persona's style.
func (p *Persona) styled(name string, args map[string]any) turn {
	b, _ := json.Marshal(args)
	textCall := func(s string) turn {
		p.mu.Lock()
		p.Stats.TextCalls++
		p.mu.Unlock()
		return turn{text: s}
	}
	switch p.ToolStyle {
	case "hermes":
		return textCall(fmt.Sprintf("I'll do that.\n<tool_call>\n{\"name\": %q, \"arguments\": %s}\n</tool_call>", name, b))
	case "qwen":
		var sb strings.Builder
		fmt.Fprintf(&sb, "<function=%s>\n", name)
		for k, v := range args {
			fmt.Fprintf(&sb, "<parameter=%s>\n%v\n</parameter>\n", k, v)
		}
		sb.WriteString("</function>")
		return textCall(sb.String())
	case "fenced":
		return textCall(fmt.Sprintf("Next step:\n```json\n{\"name\": %q, \"arguments\": %s}\n```", name, b))
	case "broken":
		// trailing comma and the arguments double-encoded as a string
		s := string(b)
		s = s[:len(s)-1] + ",}"
		enc, _ := json.Marshal(s)
		return turn{call: &toolCall{name: name, args: string(enc)}}
	case "alias":
		alias := map[string]string{"find_files": "glob", "grep": "search_files", "write_file": "create_file", "read_file": "cat"}[name]
		renamed := map[string]any{}
		for k, v := range args {
			switch k {
			case "path":
				k = "file_path"
			case "content":
				k = "file_text"
			case "pattern":
				k = "query"
			}
			renamed[k] = v
		}
		rb, _ := json.Marshal(renamed)
		return turn{call: &toolCall{name: alias, args: string(rb)}}
	}
	return turn{call: &toolCall{name: name, args: string(b)}}
}

func (p *Persona) station(stage string, c convo) turn {
	title := "item"
	if m := titleRE.FindStringSubmatch(c.first); m != nil {
		title = m[1]
	}
	if c.results == 0 {
		return p.styled("grep", map[string]any{"pattern": "TODO", "glob": "*"})
	}
	verdict := func(v, body string) turn {
		p.mu.Lock()
		p.Stats.Verdicts[stage+":"+v]++
		p.mu.Unlock()
		if v == "" {
			return turn{text: "## " + stage + ": " + title + "\n\n" + body}
		}
		return turn{text: "## " + stage + ": " + title + "\n\n" + body + "\n\nVERDICT: " + v}
	}
	if stage != "review" && stage != "plan-review" {
		return turn{text: "## " + stage + ": " + title + "\n\nAcceptance criteria:\n1. Valid input works.\n2. Empty input errors clearly."}
	}
	if stage == "plan-review" {
		return verdict("PASS", "The plan is small and testable.")
	}
	if p.Review == "late" && c.asked {
		return verdict("PASS", "Every acceptance criterion is met.")
	}
	p.mu.Lock()
	p.seen[title]++
	visits := p.seen[title]
	p.mu.Unlock()
	switch p.Review {
	case "late":
		// forgets the verdict, gives it when asked
		if !c.asked {
			return verdict("", "Every acceptance criterion looks met.")
		}
		return verdict("PASS", "Every acceptance criterion is met.")
	case "strict-once":
		if visits == 1 {
			return verdict("FAIL", "1. The empty-input case is not handled.\n2. No test covers the error path.")
		}
	case "always-fail":
		return verdict("FAIL", "1. This does not meet the bar.")
	case "no-verdict":
		return verdict("", "Looks fine to me, I think.")
	}
	return verdict("PASS", "Every acceptance criterion is met.")
}

// Snapshot copies a persona's counters.
func (p *Persona) Snapshot() PersonaStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.Stats
	s.Verdicts = map[string]int64{}
	for k, v := range p.Stats.Verdicts {
		s.Verdicts[k] = v
	}
	return s
}
