package view

import (
	"fmt"
	"html/template"
	"io"
	"time"

	"github.com/chasehammett/relay/internal/pipeline"
)

var funcs = template.FuncMap{
	"pct":   func(f float64) string { return fmt.Sprintf("%.2f%%", f) },
	"money": func(f float64) string { return fmt.Sprintf("$%.4f", f) },
	"dur":   func(d time.Duration) string { return d.Round(time.Millisecond).String() },
	"short": func(s string) string {
		if len(s) > 12 {
			return s[:12]
		}
		return s
	},
	"landed": func(outs []pipeline.Outcome) int {
		n := 0
		for _, o := range outs {
			if o.Status == pipeline.StatusMerged {
				n++
			}
		}
		return n
	},
}

var page = template.Must(template.New("run").Funcs(funcs).Parse(tmpl))

// Render writes the page as one self-contained HTML document.
func Render(w io.Writer, p *Page) error { return page.Execute(w, p) }

const tmpl = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>relay run {{.Report.RunID}}</title>
<style>
:root {
  --bg: #fafaf9; --card: #ffffff; --text: #1c1917; --muted: #78716c; --line: #e7e5e4;
  --agent: #6366f1; --agent-error: #d97706; --pass: #16a34a; --fail: #dc2626; --phase: #f5f5f4;
  --good-bg: #dcfce7; --good: #166534; --bad-bg: #fee2e2; --bad: #991b1b;
}
@media (prefers-color-scheme: dark) {
  :root {
    --bg: #0c0a09; --card: #1c1917; --text: #f5f5f4; --muted: #a8a29e; --line: #292524;
    --agent: #818cf8; --agent-error: #fbbf24; --pass: #4ade80; --fail: #f87171; --phase: #292524;
    --good-bg: #14532d; --good: #bbf7d0; --bad-bg: #7f1d1d; --bad: #fecaca;
  }
}
* { box-sizing: border-box; }
body { margin: 0; background: var(--bg); color: var(--text); font: 14px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif; }
main { max-width: 1100px; margin: 0 auto; padding: 32px 20px 64px; }
h1 { font-size: 20px; margin: 0 0 4px; }
h2 { font-size: 15px; margin: 32px 0 12px; }
.goal { color: var(--muted); margin: 0 0 20px; }
.chip { display: inline-block; padding: 2px 10px; border-radius: 999px; font-weight: 600; font-size: 12px; }
.chip.good { background: var(--good-bg); color: var(--good); }
.chip.bad { background: var(--bad-bg); color: var(--bad); }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 12px; }
.card { background: var(--card); border: 1px solid var(--line); border-radius: 10px; padding: 12px 14px; }
.card .k { color: var(--muted); font-size: 12px; }
.card .v { font-size: 18px; font-weight: 600; }
.verdict { background: var(--card); border: 1px solid var(--line); border-radius: 10px; padding: 12px 14px; margin-top: 12px; }
.timeline { background: var(--card); border: 1px solid var(--line); border-radius: 10px; padding: 12px 14px; }
.trow { display: grid; grid-template-columns: 160px 1fr; align-items: center; min-height: 30px; border-bottom: 1px solid var(--line); }
.trow:last-child { border-bottom: 0; }
.tlabel { font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding-right: 8px; }
.tlabel small { display: block; font-weight: 400; color: var(--muted); }
.track { position: relative; height: 22px; }
.bar { position: absolute; top: 3px; height: 16px; border-radius: 4px; font-size: 10px; line-height: 16px; color: #fff; padding: 0 4px; overflow: hidden; white-space: nowrap; }
.bar.phase { top: 0; height: 22px; background: var(--phase); }
.bar.agent { background: var(--agent); }
.bar.agent-error { background: var(--agent-error); color: #1c1917; }
.bar.gate-pass { background: var(--pass); }
.bar.gate-fail { background: var(--fail); }
.axis { position: relative; height: 18px; margin-left: 160px; color: var(--muted); font-size: 11px; }
.axis span { position: absolute; transform: translateX(-50%); }
.axis span:first-child { transform: none; }
.axis span:last-child { transform: translateX(-100%); }
.legend { display: flex; gap: 16px; flex-wrap: wrap; color: var(--muted); font-size: 12px; margin-top: 8px; }
.legend i { display: inline-block; width: 10px; height: 10px; border-radius: 3px; margin-right: 5px; vertical-align: -1px; }
table { width: 100%; border-collapse: collapse; background: var(--card); border: 1px solid var(--line); border-radius: 10px; overflow: hidden; }
th, td { text-align: left; padding: 8px 12px; border-bottom: 1px solid var(--line); vertical-align: top; }
th { color: var(--muted); font-weight: 500; font-size: 12px; }
tr:last-child td { border-bottom: 0; }
td.num, th.num { text-align: right; font-variant-numeric: tabular-nums; }
.err { color: var(--muted); font-size: 12px; white-space: pre-wrap; }
footer { color: var(--muted); font-size: 12px; margin-top: 32px; }
code { font-size: 12px; }
</style>
</head>
<body>
<main>
<h1>relay run <code>{{.Report.RunID}}</code>
 {{if .Report.Passed}}<span class="chip good">passed</span>{{else}}<span class="chip bad">not passed</span>{{end}}</h1>
<p class="goal">{{.Report.Goal}}</p>

<div class="cards">
  <div class="card"><div class="k">tasks landed</div><div class="v">{{landed .Report.Outcomes}} / {{len .Report.Outcomes}}</div></div>
  <div class="card"><div class="k">rounds</div><div class="v">{{.Report.Rounds}}</div></div>
  <div class="card"><div class="k">gates on merged result</div><div class="v">{{if .Report.GatesPassed}}pass{{else}}fail{{end}}</div></div>
  <div class="card"><div class="k">duration</div><div class="v">{{dur .Duration}}</div></div>
  <div class="card"><div class="k">metered cost</div><div class="v">{{money .TotalCost}}</div></div>
  <div class="card"><div class="k">retries · fallbacks · breaker trips</div><div class="v">{{.Report.Resilience.CallRetries}} · {{.Report.Resilience.Fallbacks}} · {{.Report.Resilience.BreakerTrips}}</div></div>
</div>
{{with .Report.Verdict.Summary}}<div class="verdict"><strong>Verifier:</strong> {{.}}</div>{{end}}

{{if .Rows}}
<h2>Timeline</h2>
<div class="timeline">
{{range .Rows}}
  <div class="trow">
    <div class="tlabel">{{.Label}}<small>{{.Detail}}</small></div>
    <div class="track">{{range .Bars}}<div class="bar {{.Kind}}" style="left: {{pct .Left}}; width: {{pct .Width}}" title="{{.Title}}">{{.Label}}</div>{{end}}</div>
  </div>
{{end}}
  <div class="axis">{{range .Ticks}}<span style="left: {{pct .Left}}">{{.Label}}</span>{{end}}</div>
  <div class="legend">
    <span><i style="background: var(--agent)"></i>agent call</span>
    <span><i style="background: var(--agent-error)"></i>failed call</span>
    <span><i style="background: var(--pass)"></i>gate passed</span>
    <span><i style="background: var(--fail)"></i>gate failed</span>
  </div>
</div>
{{end}}

<h2>Tasks</h2>
<table>
<tr><th>round</th><th>task</th><th>status</th><th class="num">attempts</th><th>landed by</th><th>route</th></tr>
{{range .Report.Outcomes}}
<tr>
  <td>{{.Round}}</td>
  <td><strong>{{.Task.ID}}</strong> {{.Task.Title}}{{if .Error}}<div class="err">{{.Error}}</div>{{end}}</td>
  <td>{{if eq .Status "merged"}}<span class="chip good">merged</span>{{else}}<span class="chip bad">{{.Status}}</span>{{end}}</td>
  <td class="num">{{.Attempts}}</td>
  <td>{{.Agent}}{{if .Escalated}} (escalated){{end}}</td>
  <td>{{.Route}}</td>
</tr>
{{end}}
</table>

{{if .Agents}}
<h2>Agents</h2>
<table>
<tr><th>agent</th><th class="num">calls</th><th class="num">failed</th><th class="num">tokens in / out</th><th class="num">time</th><th class="num">cost</th></tr>
{{range .Agents}}
<tr><td>{{.Agent}}</td><td class="num">{{.Calls}}</td><td class="num">{{.Failures}}</td><td class="num">{{.In}} / {{.Out}}</td><td class="num">{{dur .Time}}</td><td class="num">{{money .Cost}}</td></tr>
{{end}}
</table>
{{end}}

<footer>
Review: <code>git diff {{short .Report.Base}}..{{.Report.Integration}}</code> · Merge: <code>git merge {{.Report.Integration}}</code><br>
Generated by relay view from report.json, trace.jsonl and ledger.jsonl.
</footer>
</main>
</body>
</html>
`
