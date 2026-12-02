# relay

**Multi-agent orchestration for coding agents, measured against hidden tests.**

relay runs a planner, parallel workers and a verifier over any mix of coding agents (Claude Code, Codex, OpenCode, Amazon Ergo on Bedrock, anything with a CLI). It survives agents that fail, and it proves whether the orchestration actually works by grading it on real commits whose tests the agents never see.

```
goal ─► Planner ─► tasks + dependencies ─► Workers in parallel git worktrees
                                              │ gates fail → retry with the error
                                              │ still failing → escalate to a stronger agent
                                              │ agent down → retry, fallback, circuit breaker
                                              ▼
                                  merged on relay/<run>/integration
                                              │
                               gates + Verifier ─► pass, or fix tasks → next round
```

## Three things it does

**1. Orchestrate.** A strong model plans and reviews; a cheap model does most of the implementation; your build and test commands decide what passes. Tasks run in dependency waves, each in its own git worktree, and merge into one integration branch. Your checkout is never touched.

**2. Measure.** `relay mine` turns a repository's git history into tasks with hidden tests, using SWE-bench's construction and grading rules. `relay eval` runs relay, each feature switched off (ablations), single-agent baselines, and chaos scenarios on the same tasks, then reports resolve rates with confidence intervals, cost per resolved task, paired significance tests, and how often relay's own verdict was wrong.

**3. Survive failures.** Every agent call has retries with exponential backoff and jitter, a configured fallback agent, and a per-agent circuit breaker. Chaos scenarios break each role on purpose and check the one invariant that matters: **a failure never turns into a reported success.**

## See it work in a minute, no API keys

```sh
./examples/script-agents/demo.sh   # one relay run: plan, retry after a failed gate, merge, verify
./examples/eval-demo/demo.sh       # mine tasks, then grade relay and five chaos scenarios
```

The eval demo builds a small Go repository with real history, mines three tasks from it, and grades everything on the hidden tests:

```
## Harness checks
- oracle-gold: 3/3 resolved (must be 100%) PASS
- oracle-delete-tests: 0/3 resolved (must be 0%) PASS
- oracle-empty: 0/3 resolved (must be 0%) PASS

## Resilience (chaos scenarios)
| scenario      | resolved | unbroken baseline | retries | fallbacks | breaker trips | aborted | false accepts |
| planner-blip  | 3/3      | 3/3               | 3       | 0         | 0             | 0       | 0             |
| verifier-down | 3/3      | 3/3               | 3       | 3         | 0             | 0       | 0             |
| worker-down   | 3/3      | 3/3               | 3       | 3         | 0             | 0       | 0             |
| worker-flaky  | 3/3      | 3/3               | 3       | 0         | 0             | 0       | 0             |
| worker-noop   | 3/3      | 3/3               | 0       | 0         | 0             | 0       | 0             |

Invariant PASS: no injected fault produced a reported success that the hidden tests reject.
```

Each fault is recovered by a different mechanism: the planner blip and flaky worker by retries, the dead worker and dead verifier by fallbacks, and the silent no-op worker by escalation. The demo uses scripted agents, so these numbers show that the machinery works. They are not a claim about any model. Point `relay eval` at real agents for that.

## Use it

```sh
go install github.com/chasehammett/relay/cmd/relay@latest
cd your-repo
relay init                                   # writes relay.json; set the Ergo model_id
relay plan "add rate limiting to /login"     # see the plan only
relay run  "add rate limiting to /login"     # plan, implement, verify
git diff main..relay/<run-id>/integration    # review, then merge yourself
```

Measure it on your own code. Use commits from after your models' training cutoff, because older public commits may have been memorised:

```sh
relay mine   -repo . -since 2026-06-01 -out tasks.jsonl
relay eval   -tasks tasks.jsonl -ablate relay.json -chaos relay.json -out results.jsonl
relay report -results results.jsonl -out report.md
relay export -results results.jsonl -solver relay      # SWE-bench predictions for independent grading
```

Describe it to other agent tooling:

```sh
relay spec -c relay.json > relay.agentspec.json        # Oracle Open Agent Specification flow
```

## Configuration

```json
{
  "agents": {
    "claude": { "type": "cli", "command": ["claude", "-p", "--permission-mode", "acceptEdits", "{prompt}"] },
    "ergo":   { "type": "bedrock", "model_id": "<from Bedrock console>", "region": "us-east-1",
                "price_in_per_mtok": 1.0, "price_out_per_mtok": 3.0, "allow_shell": true }
  },
  "roles": { "planner": "claude", "worker": "ergo", "escalation": "claude", "verifier": "claude" },
  "gates": [ { "name": "build", "run": "go build ./..." }, { "name": "test", "run": "go test ./..." } ],
  "max_attempts": 3, "escalation_attempts": 1, "parallel": 3, "max_rounds": 2, "budget_usd": 10,
  "resilience": { "call_retries": 2, "backoff_seconds": 2, "breaker_threshold": 3,
                  "fallbacks": { "ergo": "claude" } }
}
```

- `{prompt}` must be its own argument. It is never passed through a shell.
- Commands starting with `./` resolve against the config file's directory.
- Bedrock uses the standard AWS credential chain.
- Full reference: [docs/DESIGN.md](docs/DESIGN.md#configuration-reference).

## Standards it follows

| standard | where |
|---|---|
| [OpenTelemetry GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai) | every run emits `invoke_workflow` / `plan` / `invoke_agent` spans to `.relay/runs/<id>/trace.jsonl`, and to any OTLP backend when `OTEL_EXPORTER_OTLP_ENDPOINT` is set |
| [Oracle Open Agent Specification](https://blogs.oracle.com/ai-and-datascience/post/introducing-open-agent-specification) | `relay spec` exports the pipeline as an Agent Spec Flow; CI checks that Oracle's `pyagentspec` SDK loads it |
| [SWE-bench](https://www.swebench.com) task and prediction formats | `relay mine` writes SWE-bench-shaped instances; `relay export` writes predictions the official harness can grade |

## Project layout

```
cmd/relay/              CLI: one file per command (run, mine, eval, spec, ...)
internal/pipeline/      the orchestrator: planner, workers, verifier, resilience, tracing
internal/agent/         Agent interface; CLI adapter; Bedrock adapter with a sandboxed tool loop
internal/bench/         evaluation harness: mining, grading, solvers, chaos, statistics, report
internal/workspace/     git worktrees and the integration branch
internal/gates/         build/test/lint runner
internal/config/        relay.json schema, validation, agent construction
internal/telemetry/     OpenTelemetry setup and attribute names
internal/agentspec/     Oracle Agent Spec export
internal/ledger/        per-call cost and outcome ledger
docs/                   DESIGN.md, EVALUATION.md, RESILIENCE.md
examples/               keyless demos
scripts/                validate_agentspec.py (runs Oracle's SDK against the export)
```

`internal/pipeline/doc.go` and `internal/bench/doc.go` map each file to its stage.

## Testing

```sh
make check     # gofmt, go vet, go test -race -cover
```

There are 67 tests, all run under the race detector. Coverage is 62–98% per package, and most packages are above 80%. The CLI is tested end to end by building the binary and running it.
- **Pipeline tests:** run on real git repositories with scripted agents.
- **Harness tests:** a purpose-built repository whose history covers every mining rule: a new function, a bug fix, a flaky test, docs-only, tests-only and no-op commits. Adversarial solvers rewrite hidden tests, delete tests, introduce regressions, and try to read the fix from git history.
- **Chaos tests:** take down each role on purpose.

The evaluation work caught two real bugs, both now fixed and covered by regression tests. Relay used to report success when a planned task never landed. It also used to accept an agent that "succeeded" without changing anything. See [docs/DESIGN.md](docs/DESIGN.md#bugs-the-evaluation-found).

## Docs

- [DESIGN.md](docs/DESIGN.md): architecture and the reasoning behind each decision
- [EVALUATION.md](docs/EVALUATION.md): how tasks are mined and graded, and how to read the report
- [RESILIENCE.md](docs/RESILIENCE.md): failure handling, chaos scenarios and the safety invariant

## License

MIT
