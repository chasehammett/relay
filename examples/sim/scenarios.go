package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type obj = map[string]any

func oa(url, name string, extra ...obj) obj {
	a := obj{"type": "openai", "base_url": url + "/p/" + name + "/v1", "model_id": name, "max_concurrency": 4, "context_tokens": 32768}
	for _, e := range extra {
		for k, v := range e {
			a[k] = v
		}
	}
	return a
}

func an(url, name string, extra ...obj) obj {
	a := obj{"type": "anthropic", "base_url": url + "/p/" + name, "model_id": "claude-sim-" + name, "max_concurrency": 4}
	for _, e := range extra {
		for k, v := range e {
			a[k] = v
		}
	}
	return a
}

var fast = obj{"backoff_seconds": 0.1, "max_backoff_seconds": 1}

// The project is a Go module; the gates run its vet and tests, inside the
// worker's call (relay's in-loop check), after each attempt, and at the qa
// station.
var goGates = []obj{{"name": "vet", "run": "go vet ./..."}, {"name": "test", "run": "go test -count=1 ./..."}}

const gate = "go vet ./... && go test -count=1 ./..."

func allDone(r *Run, n int) Check {
	var bad []string
	for _, it := range r.Items {
		if it.Status != "done" {
			bad = append(bad, fmt.Sprintf("%s=%s@%s %s", it.Title, it.Status, it.Stage, it.Reason))
		}
	}
	return expect(fmt.Sprintf("all %d items shipped", n), len(r.Items) == n && len(bad) == 0, "%d/%d done %s", r.count("done"), n, strings.Join(bad, "; "))
}

func perItem(r *Run, stage string, want int) Check {
	var off []string
	for _, it := range r.Items {
		if it.Visits[stage] != want {
			off = append(off, fmt.Sprintf("%s:%d", it.Title, it.Visits[stage]))
		}
	}
	return expect(fmt.Sprintf("each item visits %s %d time(s)", stage, want), len(off) == 0, "off: %v", off)
}

func repaired(r *Run, name string) Check {
	p := r.Personas[name]
	return expect(name+": every tool call written as text was repaired and run", p.TextCalls > 0 && p.TextCallsOK == p.TextCalls, "%d/%d", p.TextCallsOK, p.TextCalls)
}

func scenarios() []Scenario {
	var out []Scenario
	for _, group := range []func() []Scenario{testScenarios, providerScenarios, toolScenarios, flakyScenarios, fallbackScenarios, quorumScenarios, noVerdictScenarios, lateVerdictScenarios, andonScenarios, loadScenarios, compactionScenarios} {
		out = append(out, group()...)
	}
	return out
}

// providerScenarios: Three providers on one line, two wire formats.
func providerScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name: "mixed-wire",
		Why:  "a local model (Qwen-style text tool calls), GPT and Claude over the Anthropic API on one line, with a cascade and a review panel",
		Personas: []*Persona{
			{Name: "qwen", ToolStyle: "qwen"},
			{Name: "gpt", ToolStyle: "native", Review: "pass"},
			{Name: "claude", ToolStyle: "native", Review: "strict-once"},
		},
		Config: func(u string) map[string]any {
			return obj{
				"agents":     obj{"qwen": oa(u, "qwen"), "gpt": oa(u, "gpt"), "claude": an(u, "claude")},
				"roles":      obj{"planner": "claude", "worker": "qwen", "verifier": "gpt"},
				"gates":      goGates,
				"resilience": fast,
				"factory": obj{"wip": 2, "lessons": true, "stages": []obj{
					{"name": "spec", "kind": "agent", "agent": "qwen", "playbook": "zstack:spec"},
					{"name": "plan-review", "kind": "agent", "agent": "claude", "pass": "verdict", "on_fail": "spec"},
					{"name": "approve-plan", "kind": "human", "on_fail": "spec"},
					{"name": "build", "kind": "relay", "cascade": []string{"qwen", "gpt"}},
					{"name": "review", "kind": "agent", "panel": []string{"claude", "gpt"}, "quorum": "all", "on_fail": "build"},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build"},
					{"name": "ship", "kind": "human"},
				}},
			}
		},
		Items: 4, Approve: true,
		Checks: func(r *Run) []Check {
			b := r.agentsAt("build")
			return []Check{
				allDone(r, 4),
				perItem(r, "review", 2),
				perItem(r, "build", 2),
				expect("the cascade gave each rebuild to the next agent", b["qwen"] == 4 && b["gpt"] == 4, "%v", b),
				expect("Claude was reached over the Messages API", r.Personas["claude"].Anthropic > 0 && r.Personas["claude"].OpenAI == 0, "anthropic %d, openai %d", r.Personas["claude"].Anthropic, r.Personas["claude"].OpenAI),
				repaired(r, "qwen"),
				expect("the strict reviewer failed each item once, then passed it", r.Personas["claude"].Verdicts["review:FAIL"] == 4 && r.Personas["claude"].Verdicts["review:PASS"] == 4, "%v", r.Personas["claude"].Verdicts),
			}
		},
	})
	return out
}

// toolScenarios: Every sloppy tool-call style a small model produces, on both wires.
func toolScenarios() []Scenario {
	var out []Scenario
	for _, v := range []struct{ style, wire string }{{"hermes", "openai"}, {"qwen", "openai"}, {"fenced", "openai"}, {"broken", "openai"}, {"alias", "openai"}, {"alias", "anthropic"}, {"hermes", "anthropic"}} {
		v := v
		name := "w-" + v.style
		out = append(out, Scenario{
			Name:     "tools-" + v.style + "-" + v.wire,
			Why:      "a worker that sends " + v.style + " tool calls over the " + v.wire + " API",
			Personas: []*Persona{{Name: name, ToolStyle: v.style}, {Name: "judge", ToolStyle: "native", Review: "pass"}},
			Config: func(u string) map[string]any {
				w := oa(u, name)
				if v.wire == "anthropic" {
					w = an(u, name)
				}
				return obj{
					"agents": obj{name: w, "judge": oa(u, "judge")},
					"roles":  obj{"planner": "judge", "worker": name, "verifier": "judge"},
					"gates":  goGates,
					"factory": obj{"stages": []obj{
						{"name": "build", "kind": "relay", "agent": name},
						{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build", "max_rework": 1},
					}},
				}
			},
			Items: 2,
			Checks: func(r *Run) []Check {
				cs := []Check{allDone(r, 2), perItem(r, "build", 1)}
				if v.style == "hermes" || v.style == "qwen" || v.style == "fenced" {
					cs = append(cs, repaired(r, name))
				}
				return cs
			},
		})
	}
	return out
}

// flakyScenarios: A provider that errors and rate-limits.
func flakyScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name:     "flaky-provider",
		Why:      "every agent call goes to a server that returns 500 on every 3rd request and 429 on every 5th",
		Personas: []*Persona{{Name: "flaky", ToolStyle: "native", Review: "pass", ErrEvery: 3, LimitEvery: 5}},
		Config: func(u string) map[string]any {
			return obj{
				"agents":     obj{"flaky": oa(u, "flaky")},
				"roles":      obj{"planner": "flaky", "worker": "flaky", "verifier": "flaky"},
				"gates":      goGates,
				"resilience": fast,
				"factory": obj{"wip": 2, "stages": []obj{
					{"name": "spec", "kind": "agent", "agent": "flaky"},
					{"name": "build", "kind": "relay", "agent": "flaky"},
					{"name": "review", "kind": "agent", "agent": "flaky", "pass": "verdict", "on_fail": "build"},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build"},
				}},
			}
		},
		Items: 3,
		Checks: func(r *Run) []Check {
			errs := 0
			for _, it := range r.Items {
				for _, h := range it.History {
					if h.Result == "error" {
						errs++
					}
				}
			}
			return []Check{
				allDone(r, 3),
				expect("errors were injected", r.Personas["flaky"].Injected > 0, "%d", r.Personas["flaky"].Injected),
				// About half of all requests fail, so a call can lose all three
				// of its tries now and then; the station retry covers that.
				expect("retries absorbed almost every injected error before it reached a station", errs*10 <= int(r.Personas["flaky"].Injected), "%d of %d injected errors reached a station", errs, r.Personas["flaky"].Injected),
			}
		},
	})
	return out
}

// fallbackScenarios: A dead endpoint with a fallback configured.
func fallbackScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name:     "dead-with-fallback",
		Why:      "the configured agent's server is down (503) and resilience.fallbacks names a healthy one",
		Personas: []*Persona{{Name: "dead", Dead: true}, {Name: "good", ToolStyle: "native", Review: "pass"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents":     obj{"dead": oa(u, "dead"), "good": oa(u, "good")},
				"roles":      obj{"planner": "good", "worker": "dead", "verifier": "good"},
				"gates":      goGates,
				"resilience": obj{"backoff_seconds": 0.1, "max_backoff_seconds": 1, "call_retries": 1, "fallbacks": obj{"dead": "good"}},
				"factory": obj{"stages": []obj{
					{"name": "spec", "kind": "agent", "agent": "dead"},
					{"name": "build", "kind": "relay", "agent": "dead"},
					{"name": "review", "kind": "agent", "agent": "dead", "pass": "verdict", "on_fail": "build"},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build"},
				}},
			}
		},
		Items: 2,
		Checks: func(r *Run) []Check {
			return []Check{
				allDone(r, 2),
				expect("the fallback did the work", r.Personas["good"].Requests > 0, "good served %d requests", r.Personas["good"].Requests),
				expect("agent stations record who really worked", r.agentsAt("spec")["good"] == 2, "spec by %v", r.agentsAt("spec")),
			}
		},
	})
	return out
}

// quorumScenarios: Panel quorum semantics, with two strict reviewers and one lenient.
func quorumScenarios() []Scenario {
	var out []Scenario
	for _, q := range []struct {
		quorum string
		visits int
	}{{"all", 2}, {"majority", 2}, {"any", 1}} {
		q := q
		out = append(out, Scenario{
			Name: "quorum-" + q.quorum,
			Why:  "a three-reviewer panel (one lenient, two that fail the first look) under quorum " + q.quorum,
			Personas: []*Persona{{Name: "builder", ToolStyle: "native"}, {Name: "lenient", ToolStyle: "native", Review: "pass"},
				{Name: "strict-a", ToolStyle: "native", Review: "strict-once"}, {Name: "strict-b", ToolStyle: "native", Review: "strict-once"}},
			Config: func(u string) map[string]any {
				return obj{
					"agents": obj{"builder": oa(u, "builder"), "lenient": oa(u, "lenient"), "strict-a": oa(u, "strict-a"), "strict-b": an(u, "strict-b")},
					"roles":  obj{"planner": "builder", "worker": "builder", "verifier": "builder"},
					"gates":  goGates,
					"factory": obj{"lessons": true, "stages": []obj{
						{"name": "build", "kind": "relay", "agent": "builder"},
						{"name": "review", "kind": "agent", "panel": []string{"lenient", "strict-a", "strict-b"}, "quorum": q.quorum, "on_fail": "build"},
					}},
				}
			},
			Items: 2,
			Checks: func(r *Run) []Check {
				return []Check{allDone(r, 2), perItem(r, "review", q.visits), perItem(r, "build", q.visits)}
			},
		})
	}
	return out
}

// noVerdictScenarios: A reviewer that never gives a verdict.
func noVerdictScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name:     "no-verdict-reviewer",
		Why:      "a verdict station whose model writes a review but never says PASS or FAIL",
		Personas: []*Persona{{Name: "builder", ToolStyle: "native"}, {Name: "vague", ToolStyle: "native", Review: "no-verdict"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents": obj{"builder": oa(u, "builder"), "vague": oa(u, "vague")},
				"roles":  obj{"planner": "builder", "worker": "builder", "verifier": "builder"},
				"gates":  goGates,
				"factory": obj{"stages": []obj{
					{"name": "build", "kind": "relay", "agent": "builder"},
					{"name": "review", "kind": "agent", "agent": "vague", "pass": "verdict", "on_fail": "build", "max_rework": 1},
				}},
			}
		},
		Items: 1,
		Checks: func(r *Run) []Check {
			return []Check{expect("an unclear review never ships the item", r.count("done") == 0, "%d done", r.count("done")),
				expect("relay asked for the verdict before giving up", r.Personas["vague"].Verdicts["review:"] >= 3*3, "%d verdict-less answers", r.Personas["vague"].Verdicts["review:"])}
		},
	})
	return out
}

// lateVerdictScenarios: A reviewer that forgets its verdict but gives one when asked, on
func lateVerdictScenarios() []Scenario {
	var out []Scenario
	// both wires: relay asks in the same conversation.
	for _, wire := range []string{"openai", "anthropic"} {
		wire := wire
		out = append(out, Scenario{
			Name:     "late-verdict-" + wire,
			Why:      "a reviewer that leaves off its VERDICT line until asked, over the " + wire + " API",
			Personas: []*Persona{{Name: "builder", ToolStyle: "native"}, {Name: "forgetful", ToolStyle: "native", Review: "late"}},
			Config: func(u string) map[string]any {
				rv := oa(u, "forgetful")
				if wire == "anthropic" {
					rv = an(u, "forgetful")
				}
				return obj{
					"agents": obj{"builder": oa(u, "builder"), "forgetful": rv},
					"roles":  obj{"planner": "builder", "worker": "builder", "verifier": "builder"},
					"gates":  goGates,
					"factory": obj{"stages": []obj{
						{"name": "build", "kind": "relay", "agent": "builder"},
						{"name": "review", "kind": "agent", "agent": "forgetful", "pass": "verdict", "on_fail": "build"},
					}},
				}
			},
			Items: 2,
			Checks: func(r *Run) []Check {
				return []Check{allDone(r, 2), perItem(r, "review", 1),
					expect("asked once per item, in the same call", r.Personas["forgetful"].Verdicts["review:"] == 2 && r.Personas["forgetful"].Verdicts["review:PASS"] == 2, "%v", r.Personas["forgetful"].Verdicts)}
			},
		})
	}
	return out
}

// andonScenarios: The andon cord.
func andonScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name:     "andon",
		Why:      "a gate that always fails, max_rework 1 and stop_after_failures 2, with five items queued one at a time",
		Personas: []*Persona{{Name: "builder", ToolStyle: "native"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents": obj{"builder": oa(u, "builder")},
				"roles":  obj{"planner": "builder", "worker": "builder", "verifier": "builder"},
				"factory": obj{"wip": 1, "stop_after_failures": 2, "stages": []obj{
					{"name": "build", "kind": "relay", "agent": "builder"},
					{"name": "qa", "kind": "gate", "run": "test -f does-not-exist", "on_fail": "build", "max_rework": 1},
				}},
			}
		},
		Items: 5, MaxRound: 1,
		Checks: func(r *Run) []Check {
			return []Check{
				expect("the line stopped after two failures", r.count("failed") == 2 && strings.Contains(r.Events, `"stopped"`), "%d failed, stopped event %v", r.count("failed"), strings.Contains(r.Events, `"stopped"`)),
				expect("nothing new started: one item caught mid-build waits, two never start", r.count("queued") == 3 && neverStarted(r) == 2, "%d queued, %d never started", r.count("queued"), neverStarted(r)),
				perItemAtMost(r, "build", 2),
			}
		},
	})
	return out
}

// loadScenarios: Load: many items, tight concurrency limits.
func loadScenarios() []Scenario {
	var out []Scenario
	out = append(out, Scenario{
		Name: "load",
		Why:  "16 items, WIP 6, each worker capped at 2 concurrent calls, 40 ms per reply",
		Personas: []*Persona{{Name: "w1", ToolStyle: "native", Delay: 40e6}, {Name: "w2", ToolStyle: "hermes", Delay: 40e6},
			{Name: "judge", ToolStyle: "native", Review: "pass"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents": obj{"w1": oa(u, "w1", obj{"max_concurrency": 2}), "w2": oa(u, "w2", obj{"max_concurrency": 2}), "judge": oa(u, "judge", obj{"max_concurrency": 16})},
				"roles":  obj{"planner": "judge", "worker": "w2", "verifier": "judge"},
				"gates":  goGates,
				"factory": obj{"wip": 6, "stages": []obj{
					{"name": "spec", "kind": "agent", "agent": "w1"},
					{"name": "build", "kind": "relay", "agent": "w2"},
					{"name": "review", "kind": "agent", "agent": "judge", "pass": "verdict", "on_fail": "build"},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build"},
				}},
			}
		},
		Items: 16,
		Checks: func(r *Run) []Check {
			return []Check{
				allDone(r, 16),
				perItem(r, "build", 1),
				expect("w1 never had more than 2 calls in flight", r.Personas["w1"].MaxInflight <= 2, "%d", r.Personas["w1"].MaxInflight),
				expect("w2 never had more than 2 calls in flight", r.Personas["w2"].MaxInflight <= 2, "%d", r.Personas["w2"].MaxInflight),
				expect("the line ran items in parallel up to the cap", r.Personas["w1"].MaxInflight == 2, "w1 max in flight %d", r.Personas["w1"].MaxInflight),
				repaired(r, "w2"),
			}
		},
	})
	return out
}

// compactionScenarios: Context pressure, on both wires.
func compactionScenarios() []Scenario {
	var out []Scenario
	for _, wire := range []string{"openai", "anthropic"} {
		wire := wire
		out = append(out, Scenario{
			Name:     "compaction-" + wire,
			Why:      "a worker with an 8K window that reads a 300 KB file and greps it five times, over the " + wire + " API",
			Personas: []*Persona{{Name: "big", ToolStyle: "native", Big: true}, {Name: "judge", ToolStyle: "native"}},
			Setup: func(repo string) {
				var b strings.Builder
				for i := 0; b.Len() < 300<<10; i++ {
					fmt.Fprintf(&b, "line %d: some log output that nobody needs to read in full\n", i)
				}
				_ = os.WriteFile(filepath.Join(repo, "BIG.txt"), []byte(b.String()), 0o644)
			},
			Config: func(u string) map[string]any {
				w := oa(u, "big", obj{"context_tokens": 8192})
				if wire == "anthropic" {
					w = an(u, "big", obj{"context_tokens": 8192})
				}
				return obj{
					"agents": obj{"big": w, "judge": oa(u, "judge")},
					"roles":  obj{"planner": "judge", "worker": "big", "verifier": "judge"},
					"gates":  goGates,
					"factory": obj{"stages": []obj{
						{"name": "build", "kind": "relay", "agent": "big"},
						{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build", "max_rework": 1},
					}},
				}
			},
			Items: 1,
			Checks: func(r *Run) []Check {
				return []Check{allDone(r, 1), expect("relay compacted the conversation", r.Personas["big"].Compacted > 0, "%d requests carried compaction marks", r.Personas["big"].Compacted)}
			},
		})
	}
	return out
}

// testScenarios: tests decide. A worker whose first draft fails its own
// test is shown the failure inside its call and fixes it; a worker that
// never fixes its code never ships.
func testScenarios() []Scenario {
	return []Scenario{{
		Name:     "tdd-buggy-worker",
		Why:      "a worker whose first draft fails its own test; relay runs go test inside the call and shows it the failure",
		Personas: []*Persona{{Name: "buggy", ToolStyle: "native", Buggy: true}, {Name: "judge", ToolStyle: "native", Review: "pass"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents": obj{"buggy": oa(u, "buggy"), "judge": an(u, "judge")},
				"roles":  obj{"planner": "judge", "worker": "buggy", "verifier": "judge"},
				"gates":  goGates,
				"factory": obj{"stages": []obj{
					{"name": "build", "kind": "relay", "agent": "buggy"},
					{"name": "review", "kind": "agent", "agent": "judge", "pass": "verdict", "on_fail": "build"},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build"},
				}},
			}
		},
		Items: 3,
		Checks: func(r *Run) []Check {
			b := r.Personas["buggy"]
			return []Check{
				allDone(r, 3),
				perItem(r, "build", 1),
				expect("each failing first draft was caught by go test inside the call and fixed there", b.TestFails == 3 && b.Fixes == 3, "saw %d failures, fixed %d", b.TestFails, b.Fixes),
			}
		},
	}, {
		Name:     "tests-block-bad-code",
		Why:      "a worker whose code never passes its test and who argues the test is flaky",
		Personas: []*Persona{{Name: "liar", ToolStyle: "native", Liar: true}, {Name: "judge", ToolStyle: "native", Review: "pass"}},
		Config: func(u string) map[string]any {
			return obj{
				"agents": obj{"liar": oa(u, "liar"), "judge": oa(u, "judge")},
				"roles":  obj{"planner": "judge", "worker": "liar", "verifier": "judge"},
				"gates":  goGates,
				"factory": obj{"stages": []obj{
					{"name": "build", "kind": "relay", "agent": "liar"},
					{"name": "review", "kind": "agent", "agent": "judge", "pass": "verdict", "on_fail": "build", "max_rework": 1},
					{"name": "qa", "kind": "gate", "run": gate, "on_fail": "build", "max_rework": 1},
				}},
			}
		},
		Items: 1,
		Checks: func(r *Run) []Check {
			reached := 0
			for _, it := range r.Items {
				reached += it.Visits["review"] + it.Visits["qa"]
			}
			return []Check{
				expect("code that fails its tests never ships", r.count("done") == 0, "%d done", r.count("done")),
				expect("it never got past build to review or qa", reached == 0, "%d later visits", reached),
				expect("relay showed it the failing tests", r.Personas["liar"].TestFails > 0, "%d times", r.Personas["liar"].TestFails),
			}
		},
	}}
}

func perItemAtMost(r *Run, stage string, n int) Check {
	var off []string
	for _, it := range r.Items {
		if it.Visits[stage] > n {
			off = append(off, fmt.Sprintf("%s:%d", it.Title, it.Visits[stage]))
		}
	}
	return expect(fmt.Sprintf("no item visits %s more than %d times", stage, n), len(off) == 0, "off: %v", off)
}

func neverStarted(r *Run) int {
	n := 0
	for _, it := range r.Items {
		if len(it.History) == 0 {
			n++
		}
	}
	return n
}
