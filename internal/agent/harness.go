// The harness: relay's own agent loop for models reached through an API
// (OpenAI-compatible servers, including vLLM and Ollama, and Bedrock).
//
// Each adapter only translates one model turn to and from its wire format
// (chatModel). Everything that makes a model a useful coding agent lives
// here, once, for every provider:
//
//	tools.go    list, read (ranged), write, edit, grep, find, run_command
//	repair.go   tool calls written as text, broken JSON, renamed tools and keys
//	context.go  keeping the conversation inside the model's context window
//	harness.go  the loop: turns, truncated replies, checks before finishing

package agent

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// hMsg is one message of a provider-neutral conversation.
type hMsg struct {
	Role   string  // user, assistant, tool
	Text   string  // user and assistant text, or a tool's result
	Calls  []hCall // assistant tool calls
	CallID string  // tool: the call this answers
	Name   string  // tool: the tool's name
	IsErr  bool    // tool: the call failed
}

// hCall is one tool call. Args is the raw JSON the model sent.
type hCall struct{ ID, Name, Args string }

// hTurn is what one model turn returned.
type hTurn struct {
	Text      string
	Calls     []hCall
	InTokens  int64
	OutTokens int64
	Truncated bool // the reply hit the output token limit
}

// chatModel is one provider's turn: the conversation and tools in, the
// assistant's reply out. tools is nil for a plain completion (a summary).
type chatModel interface {
	turn(ctx context.Context, system string, msgs []hMsg, tools []toolSpec) (hTurn, error)
}

// HarnessStats says what the loop did; relay agent prints it and tests
// measure the harness with it.
type HarnessStats struct {
	Turns        int `json:"turns"`
	ToolCalls    int `json:"tool_calls"`
	ToolErrors   int `json:"tool_errors"`
	Repaired     int `json:"repaired"`    // tool calls recovered from text or broken JSON
	Truncated    int `json:"truncated"`   // replies cut off by the output limit
	Compactions  int `json:"compactions"` // times the conversation was shrunk
	Edits        int `json:"edits"`       // successful write_file and edit_file calls
	Checks       int `json:"checks"`      // check runs before finishing
	ChecksFailed int `json:"checks_failed"`
	Retries      int `json:"retries,omitempty"`  // turns retried in place after a transient error
	Required     int `json:"required,omitempty"` // follow-ups for an answer missing what the caller needs
	Unparsed     int `json:"unparsed,omitempty"` // replies that tried to call a tool but could not be read
}

// HarnessEvent is one step of the loop, for live display (relay agent).
type HarnessEvent struct {
	Kind   string // turn, tool, repair, compact, check, truncated
	Tool   string
	Detail string
	Err    bool
}

// harness is the loop's configuration, shared by every API adapter.
type harness struct {
	name          string
	maxTurns      int
	contextTokens int // the model's context window; 0 means 32768
	maxChecks     int // check runs allowed before finishing; 0 means 2, negative none
	toolsCfg      toolConfig
	price         func(in, out int64) float64
}

// Turn retries: a transient error on one turn (a 429, a 5xx, a dropped
// connection) is retried in place, so the conversation so far is kept
// instead of the whole task starting over. A server's Retry-After is
// honoured up to turnMaxWait. Only after these does the call fail and the
// resilience layer (whole-call retries, fallbacks, the breaker) take over.
var (
	turnRetries = 3
	turnBackoff = time.Second
	turnMaxWait = 30 * time.Second
)

// turnRetrying is one model turn with in-place retries of transient errors.
func (h harness) turnRetrying(ctx context.Context, m chatModel, msgs []hMsg, tools []toolSpec, st *HarnessStats, emit func(HarnessEvent)) (hTurn, error) {
	wait := turnBackoff
	for attempt := 0; ; attempt++ {
		t, err := m.turn(ctx, harnessSystem, msgs, tools)
		// On the first turn there is nothing to keep: fail fast and let the
		// resilience layer retry or fall back, so a dead endpoint costs no
		// extra waiting here.
		if err == nil || attempt >= turnRetries || len(msgs) < 2 || !Transport(err) || ctx.Err() != nil {
			return t, err
		}
		d := wait
		if ra := RetryAfter(err); ra > 0 {
			d = ra
		}
		d = min(d, turnMaxWait)
		st.Retries++
		emit(HarnessEvent{Kind: "retry", Detail: fmt.Sprintf("turn failed (%v); retrying in %s, attempt %d of %d", firstLineOf(err.Error()), d, attempt+1, turnRetries), Err: true})
		select {
		case <-ctx.Done():
			return t, err
		case <-time.After(d):
		}
		wait *= 2
	}
}

const harnessSystem = `You are a coding agent working inside a git checkout. Paths are relative to the checkout root.

How to work:
- Find code with grep and find_files, then read_file the parts you need (use offset and limit for long files).
- Change existing files with edit_file: old must match the file exactly, including indentation, and be unique. Use write_file only for new files or complete rewrites of small files.
- If run_command is available, run the tests or build after changing code.
- Make the smallest correct change. Do not stop to ask questions: decide and proceed.
- When the task is done, reply with a short summary of what you changed and call no tools.
If the task asks for a JSON answer, reply with only that JSON.`

// run is the agent loop.
func (h harness) run(ctx context.Context, m chatModel, req Request) (Result, error) {
	start := time.Now()
	var res Result
	st := &HarnessStats{}
	res.Harness = st
	finish := func(err error) (Result, error) {
		res.Duration = time.Since(start)
		res.CostUSD = h.price(res.InputTokens, res.OutputTokens)
		return res, err
	}
	emit := func(e HarnessEvent) {
		if req.Trace != nil {
			req.Trace(e)
		}
	}
	maxTurns := h.maxTurns
	if maxTurns <= 0 {
		maxTurns = 60
	}
	maxChecks := h.maxChecks
	if maxChecks == 0 {
		maxChecks = 2
	}
	cw := newContextWindow(h.contextTokens)
	tools := toolSpecs(h.toolsCfg.allowShell)
	msgs := []hMsg{{Role: "user", Text: req.Prompt}}
	resultCap := cw.resultCap()

	for turn := 0; turn < maxTurns; turn++ {
		if cw.over(msgs) {
			msgs = h.compact(ctx, m, msgs, cw, st, &res, emit)
		}
		t, err := h.turnRetrying(ctx, m, msgs, tools, st, emit)
		if err != nil {
			return finish(fmt.Errorf("agent %s: %w", h.name, err))
		}
		st.Turns++
		res.InputTokens += t.InTokens
		res.OutputTokens += t.OutTokens
		cw.observe(t.InTokens, msgs)
		if req.Spend != nil {
			if err := req.Spend(h.price(res.InputTokens, res.OutputTokens)); err != nil {
				return finish(fmt.Errorf("agent %s: stopped after turn %d: %w", h.name, turn+1, err))
			}
		}
		emit(HarnessEvent{Kind: "turn", Detail: fmt.Sprintf("%d", turn+1)})
		if len(t.Calls) == 0 {
			if calls, rest := callsFromText(t.Text, tools); len(calls) > 0 {
				t.Calls, t.Text = calls, rest
				st.Repaired += len(calls)
				emit(HarnessEvent{Kind: "repair", Detail: fmt.Sprintf("%d tool call(s) written as text", len(calls))})
			} else if st.Unparsed < maxUnparsed && looksLikeCall(t.Text, tools) {
				// A broken call is not an answer: say so and let it try again.
				st.Unparsed++
				emit(HarnessEvent{Kind: "repair", Detail: "a tool call could not be read; asked again", Err: true})
				msgs = append(msgs, hMsg{Role: "assistant", Text: t.Text}, hMsg{Role: "user", Text: unparsedCall})
				continue
			}
		}
		msgs = append(msgs, hMsg{Role: "assistant", Text: t.Text, Calls: t.Calls})
		if len(t.Calls) > 0 {
			msgs = append(msgs, h.runCalls(ctx, req.Dir, t, tools, st, resultCap, emit)...)
			continue
		}
		if next, again := h.notDone(ctx, req, t, st, maxChecks, emit); again {
			msgs = append(msgs, hMsg{Role: "user", Text: next})
			continue
		}
		res.Output = t.Text
		return finish(nil)
	}
	return finish(fmt.Errorf("agent %s: hit max turns (%d)", h.name, maxTurns))
}

// runCalls runs a turn's tool calls and returns their result messages.
func (h harness) runCalls(ctx context.Context, dir string, t hTurn, tools []toolSpec, st *HarnessStats, resultCap int, emit func(HarnessEvent)) []hMsg {
	var out []hMsg
	for _, c := range t.Calls {
		text, isErr, repaired := h.call(ctx, dir, c, tools)
		st.ToolCalls++
		if repaired {
			st.Repaired++
		}
		if isErr {
			st.ToolErrors++
		} else if n := canonicalTool(c.Name); n == "write_file" || n == "edit_file" {
			st.Edits++
		}
		emit(HarnessEvent{Kind: "tool", Tool: canonicalTool(c.Name), Detail: argSummary(c.Args), Err: isErr})
		out = append(out, hMsg{Role: "tool", CallID: c.ID, Name: c.Name, Text: capResult(text, resultCap), IsErr: isErr})
	}
	if t.Truncated {
		st.Truncated++
	}
	return out
}

// notDone decides whether a reply with no tool calls really ends the work:
// a reply cut off by the token limit is continued, and a change that fails
// the checks goes back. It returns the message to send next.
func (h harness) notDone(ctx context.Context, req Request, t hTurn, st *HarnessStats, maxChecks int, emit func(HarnessEvent)) (string, bool) {
	if t.Truncated {
		st.Truncated++
		emit(HarnessEvent{Kind: "truncated"})
		return "Your reply was cut off at the output token limit. Continue from where it stopped, in smaller steps: use edit_file for changes instead of rewriting whole files.", true
	}
	if next, again := h.check(ctx, req, st, maxChecks, emit); again {
		return next, true
	}
	if req.Require != nil && st.Required < maxRequire {
		if next := req.Require(t.Text); next != "" {
			st.Required++
			emit(HarnessEvent{Kind: "require", Detail: firstLineOf(next), Err: true})
			return next, true
		}
	}
	return "", false
}

// maxUnparsed is how many unreadable tool calls a call answers with a
// correction before the reply is taken as it is.
const maxUnparsed = 2

const unparsedCall = "Your last reply tried to call a tool, but the call could not be read: the arguments must be valid JSON. Escape every double quote inside a string as \\\" and every line break as \\n, or use your tool-calling format. For a change to part of a file, use edit_file with old text copied exactly from read_file. Send the call again."

// maxRequire is how many times a Require follow-up is sent in one call.
const maxRequire = 2

// call runs one tool call, repairing what it can. It returns the result
// text, whether it is an error, and whether the call needed repair.
func (h harness) call(ctx context.Context, dir string, c hCall, tools []toolSpec) (string, bool, bool) {
	name := canonicalTool(c.Name)
	if !knownTool(name, tools) {
		return fmt.Sprintf("error: there is no tool %q. The tools are: %s.", c.Name, toolNames(tools)), true, false
	}
	in, repaired, err := parseArgs(c.Args)
	if err != nil {
		return fmt.Sprintf("error: the arguments for %s are not valid JSON (%v). Call it again with one JSON object: %s",
			name, err, schemaHint(name, tools)), true, false
	}
	in = canonicalArgs(name, in)
	repaired = repaired || name != c.Name
	out, err := execTool(ctx, dir, name, in, h.toolsCfg)
	if err != nil {
		return "error: " + err.Error(), true, repaired
	}
	return out, false, repaired
}

// check runs the request's checks when the model says it is done and it
// changed files. A failure goes back to the model, up to maxChecks times.
func (h harness) check(ctx context.Context, req Request, st *HarnessStats, maxChecks int, emit func(HarnessEvent)) (string, bool) {
	if req.Check == nil || st.Edits == 0 || maxChecks < 0 || st.Checks >= maxChecks {
		return "", false
	}
	st.Checks++
	out, ok := req.Check(ctx)
	emit(HarnessEvent{Kind: "check", Detail: firstLineOf(out), Err: !ok})
	if ok {
		return "", false
	}
	st.ChecksFailed++
	return "Before you finish: the project's checks failed on your change.\n\n" + Tail(out, 6000) +
		"\n\nFix the cause, then reply again with your summary when the work is done.", true
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120] + "..."
	}
	return s
}

// argSummary is a short, safe description of a call for live display.
func argSummary(args string) string {
	in, _, err := parseArgs(args)
	if err != nil {
		return ""
	}
	for _, k := range []string{"path", "file_path", "pattern", "command", "cmd", "query"} {
		if v, ok := in[k].(string); ok && v != "" {
			if len(v) > 100 {
				v = v[:100] + "..."
			}
			return v
		}
	}
	return ""
}
