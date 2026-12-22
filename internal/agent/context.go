// Keeping the conversation inside the model's context window. Every tool
// result stays in the conversation, so a long task outgrows a 32K or 64K
// open model well before it is done. Near the limit the loop first elides
// old tool output and file contents the model wrote (it can read them
// again), then, if that is not enough, has the model summarise its progress
// and continues from the task plus that summary.

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// contextWindow estimates how full the model's context is.
type contextWindow struct {
	tokens     int   // the model's window
	lastPrompt int64 // prompt tokens the server reported on the last turn
	lastChars  int   // conversation size, in characters, at that turn
}

func newContextWindow(tokens int) *contextWindow {
	if tokens <= 0 {
		tokens = 32768
	}
	return &contextWindow{tokens: tokens}
}

// charsPerToken is deliberately low: code and JSON tokenise densely, and an
// estimate that runs high only compacts a little early.
const charsPerToken = 3

func convChars(msgs []hMsg) int {
	n := len(harnessSystem)
	for _, m := range msgs {
		n += len(m.Text) + 16
		for _, c := range m.Calls {
			n += len(c.Name) + len(c.Args) + 16
		}
	}
	return n
}

// estimate is the conversation's size in tokens. It starts from what the
// server last reported and adds an estimate for what came after.
func (w *contextWindow) estimate(msgs []hMsg) int {
	chars := convChars(msgs)
	if w.lastPrompt > 0 && chars >= w.lastChars {
		return int(w.lastPrompt) + (chars-w.lastChars)/charsPerToken
	}
	return chars / charsPerToken
}

// observe records the server's prompt-token count for the conversation as
// it was sent.
func (w *contextWindow) observe(promptTokens int64, sent []hMsg) {
	if promptTokens > 0 {
		w.lastPrompt, w.lastChars = promptTokens, convChars(sent)
	}
}

// over reports whether the next turn would leave too little room: the
// reply and its tool results need about a third of the window.
func (w *contextWindow) over(msgs []hMsg) bool {
	return w.estimate(msgs) > w.tokens*65/100
}

// resultCap bounds one tool result so that a single read cannot fill a
// small window: a quarter of it, and never more than 30,000 characters.
func (w *contextWindow) resultCap() int {
	return min(30000, w.tokens*charsPerToken/4)
}

// capResult keeps the start and the end of a long result: a file's head
// and a command's final lines both matter.
func capResult(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	head := limit * 2 / 3
	tail := limit - head
	return s[:head] + fmt.Sprintf("\n[... %d characters cut to fit the context; read a smaller range if you need them ...]\n", len(s)-limit) + s[len(s)-tail:]
}

// keepRecent is how many of the latest tool results stay whole.
const keepRecent = 4

// compact shrinks the conversation in two steps and returns the new one.
func (h harness) compact(ctx context.Context, m chatModel, msgs []hMsg, w *contextWindow, st *HarnessStats, res *Result, emit func(HarnessEvent)) []hMsg {
	st.Compactions++
	before := w.estimate(msgs)
	msgs = elide(msgs)
	w.lastPrompt = 0 // the server's count no longer describes this conversation
	if !w.over(msgs) {
		emit(HarnessEvent{Kind: "compact", Detail: fmt.Sprintf("elided old tool output: ~%d -> ~%d tokens", before, w.estimate(msgs))})
		return msgs
	}
	summary, err := h.summarize(ctx, m, msgs, res)
	if err != nil || strings.TrimSpace(summary) == "" {
		// Without a summary, keep the task and the newest exchanges.
		emit(HarnessEvent{Kind: "compact", Detail: "summary failed; dropped the oldest exchanges", Err: true})
		return dropOldest(msgs, w)
	}
	emit(HarnessEvent{Kind: "compact", Detail: fmt.Sprintf("summarised progress: ~%d tokens -> ~%d", before, (len(msgs[0].Text)+len(summary))/charsPerToken)})
	return []hMsg{{Role: "user", Text: msgs[0].Text +
		"\n\n## Your progress so far\n\nThe conversation was compacted to fit your context window. These are your own notes on what you have done; the files on disk reflect it. Continue the task from here.\n\n" + summary}}
}

// elide replaces old tool results and old write_file contents with a short
// note. The message structure (every call and its result) is kept, so the
// conversation stays valid for every API.
func elide(msgs []hMsg) []hMsg {
	out := make([]hMsg, len(msgs))
	copy(out, msgs)
	seen := 0
	for i := len(out) - 1; i >= 0; i-- {
		switch out[i].Role {
		case "tool":
			seen++
			if seen > keepRecent && len(out[i].Text) > 300 {
				out[i].Text = out[i].Text[:200] + fmt.Sprintf("\n[... %d characters elided to save context; call the tool again if you need them]", len(out[i].Text)-200)
			}
		case "assistant":
			if seen > keepRecent {
				out[i].Calls = elideCallArgs(out[i].Calls)
			}
		}
	}
	return out
}

// elideCallArgs drops the bulk of old write_file and edit_file arguments.
func elideCallArgs(calls []hCall) []hCall {
	out := make([]hCall, len(calls))
	for i, c := range calls {
		out[i] = c
		if len(c.Args) < 400 {
			continue
		}
		var in map[string]any
		if json.Unmarshal([]byte(c.Args), &in) != nil {
			continue
		}
		for _, k := range []string{"content", "old", "new"} {
			if s, ok := in[k].(string); ok && len(s) > 200 {
				in[k] = s[:120] + fmt.Sprintf("[... %d characters elided]", len(s)-120)
			}
		}
		b, _ := json.Marshal(in)
		out[i].Args = string(b)
	}
	return out
}

const summaryPrompt = `Stop working for a moment. Your context window is nearly full, so the conversation will be replaced by your notes. Write those notes now, in Markdown, under these headings:
- Done: files created or changed, and what each change does.
- Learned: facts about the code you will need (file paths, function names, how things fit together, commands that work).
- Still to do: the remaining steps, in order.
- Problems: failing tests or errors not yet fixed, with the exact message.
Be specific and brief. Do not call tools.`

// summarize asks the model for its notes. Tool calls are not offered; the
// last message must be the user's request, so a dangling tool result gets
// a request appended after it.
func (h harness) summarize(ctx context.Context, m chatModel, msgs []hMsg, res *Result) (string, error) {
	conv := append(append([]hMsg(nil), msgs...), hMsg{Role: "user", Text: summaryPrompt})
	t, err := m.turn(ctx, harnessSystem, conv, nil)
	res.InputTokens += t.InTokens
	res.OutputTokens += t.OutTokens
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(t.Text), nil
}

// dropOldest keeps the task and as many of the newest whole exchanges (an
// assistant turn and its tool results) as fit.
func dropOldest(msgs []hMsg, w *contextWindow) []hMsg {
	for cut := 1; cut < len(msgs); cut++ {
		if msgs[cut].Role != "assistant" {
			continue
		}
		kept := append([]hMsg{{Role: "user", Text: msgs[0].Text + "\n\n[Earlier steps were dropped to fit your context window. The files on disk reflect your work so far; check them before continuing.]"}}, msgs[cut:]...)
		if !w.over(kept) {
			return kept
		}
	}
	return []hMsg{{Role: "user", Text: msgs[0].Text + "\n\n[Earlier steps were dropped to fit your context window. Check the files on disk for your work so far.]"}}
}
