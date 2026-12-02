# relay

**Multi-agent orchestration for coding agents, measured against hidden tests.**

relay runs a planner, parallel workers and a verifier over any mix of coding agents and models:
- coding CLIs: Claude Code, Codex, OpenCode
- any model on Amazon Bedrock, including Ergo
- any OpenAI-compatible API: OpenAI, OpenRouter, Groq, or local Ollama and vLLM

It survives agents that fail, and it proves whether the orchestration actually works by grading it on real commits whose tests the agents never see.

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

**New to relay?** Start with the guide in [`docs/learn/`](docs/learn/README.md). It goes from "what is a coding agent?" to running, changing and measuring relay, in eight short pages with exercises.

## Three things it does

**1. Orchestrate.** A strong model plans and reviews; cheaper models do most of the implementation; your build and test commands decide what passes. Tasks run in dependency waves, each in its own git worktree, and merge into one integration branch. Your checkout is never touched.

Workers can be a **pool** of models:
- tasks are spread across the pool
- a retry can go to a different model
- tasks the planner marks hard go straight to a stronger one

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

Each fault is recovered by a different mechanism:
- the planner blip and the flaky worker by retries
- the dead worker and the dead verifier by fallbacks
- the silent no-op worker by handing its retry to another model in the worker pool

The demo uses scripted agents, so these numbers show that the machinery works. They are not a claim about any model. Point `relay eval` at real agents for that.

## Use it

Install a release binary from [Releases](https://github.com/chasehammett/relay/releases), or build it:

```sh
go install github.com/chasehammett/relay/cmd/relay@latest
relay version
```

Then, in your repository:

```sh
relay init                                   # writes relay.json (planner Claude Code, worker Ergo on Bedrock)
relay doctor                                 # checks git, every agent's binary or credentials, gates, budget
relay plan "add rate limiting to /login"     # see the plan only
relay run  "add rate limiting to /login"     # plan, implement, verify
relay view <run-id> -open                    # HTML timeline: every call, retry, fallback and gate, with cost
relay pr   <run-id>                          # push the result and open a GitHub pull request
```

- **Interrupted?** Ctrl-C stops cleanly (agent processes included) and checkpoints the run. `relay resume <run-id>` keeps the tasks that landed and redoes only the rest.
- **Cost.** Bedrock and OpenAI-compatible agents are metered from token usage. Claude Code is metered too when its agent sets `"output": "claude-json"` (the default from `relay init`). `budget_usd` stops a run that would go over.
- **Faster gates.** A gate with `"scope": "changed"` runs only on what the task touched: `{packages}` becomes the changed Go packages and `{files}` the changed files. The merged result is always checked with the full gate.
- **Pull requests.** `relay pr` uses `GITHUB_TOKEN`, `GH_TOKEN` or your `gh` login. A run that did not pass verification opens as a draft. [`examples/github-actions/relay-on-label.yml`](examples/github-actions/relay-on-label.yml) runs relay on any issue labelled `relay` and opens the PR.

Use it from Claude Code, or any MCP client. relay serves three tools over stdio: `relay_plan`, `relay_run` (starts a run in the background) and `relay_status`.

```sh
claude mcp add relay -- relay mcp -C /path/to/repo
```

Measure it on your own code. Use commits from after your models' training cutoff, because older public commits may have been memorised:

```sh
relay mine   -repo . -since 2026-06-01 -out tasks.jsonl
relay eval   -tasks tasks.jsonl -ablate relay.json -chaos relay.json -out results.jsonl
relay report -results results.jsonl -out report.md
relay export -results results.jsonl -solver relay      # SWE-bench predictions for independent grading
```

Let the results pick the routing. Give `relay eval` a `solo:` baseline for each agent, then:

```sh
relay tune -results results.jsonl -c relay.json -o relay.tuned.json
```

The worker becomes the cheapest agent per resolved task that is not significantly worse than the strongest (exact McNemar test, p < 0.05). The strongest agent becomes the escalation only if it solves tasks the worker misses. Agents that tie form the pool. The evidence table is printed with the advice, and with fewer than 20 paired tasks the advice is marked provisional.

Describe it to other agent tooling:

```sh
relay spec -c relay.json > relay.agentspec.json        # Oracle Open Agent Specification flow
```

## Agents and routing

| `type` | runs | key |
|---|---|---|
| `cli` | any headless coding agent (`claude -p`, `codex exec --sandbox workspace-write`, `opencode run --auto`, your own script) | the agent's own login |
| `bedrock` | any Bedrock Converse model (Ergo, Claude, Nova, Kimi, ...) with relay's sandboxed file and shell tools | AWS credential chain |
| `openai` | any Chat Completions server (OpenAI, OpenRouter, Groq, Together, Ollama, vLLM, ...) with the same tools | read from an environment variable, never from the file |

```jsonc
"routing": {
  "pool": ["ergo", "kimi", "codex"],       // spread tasks across these, round robin in plan order
  "rotate_on_retry": true,                 // a retry goes to the next model in the pool
  "by_difficulty": { "hard": "claude" }    // the planner tags each task easy, medium or hard
}
```

Ready-made setups are in [`examples/configs/`](examples/configs): mixed CLI and Bedrock (`multi-model.json`), hosted OpenAI-compatible APIs (`openai-compatible.json`), and fully local through Ollama (`local-only.json`). To compare models head to head on your own tasks, run one config per model:

```sh
relay eval -tasks tasks.jsonl -solver relay:ergo.json -solver relay:kimi.json -solver relay:gpt.json
```

When a config has a pool or routes, `-ablate` adds `-single-worker`, `-no-rotation` and `-no-routing` variants. These measure whether pooling and routing pay for themselves, and the report shows which worker landed each task.

## Configuration

```json
{
  "agents": {
    "claude": { "type": "cli", "command": ["claude", "-p", "--permission-mode", "acceptEdits", "--output-format", "json", "{prompt}"],
                "output": "claude-json" },
    "ergo":   { "type": "bedrock", "model_id": "global.amazon.ergo-1.0", "region": "us-east-1",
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
cmd/relay/              CLI: one file per command (run, resume, doctor, view, pr, mcp, eval, tune, ...)
internal/pipeline/      the orchestrator: planner, workers, verifier, resilience, tracing
internal/agent/         Agent interface; CLI, Bedrock and OpenAI-compatible adapters; sandboxed tools
internal/eval/          evaluation harness: mining, grading, solvers, chaos, statistics, report
internal/workspace/     git worktrees and the integration branch
internal/gates/         build/test/lint runner
internal/config/        relay.json schema, validation, agent construction
internal/telemetry/     OpenTelemetry setup and attribute names
internal/agentspec/     Oracle Agent Spec export
internal/ledger/        per-call cost and outcome ledger
internal/doctor/        preflight checks behind `relay doctor`
internal/view/          trace + ledger + report into the HTML run timeline
internal/github/        GitHub REST client and pull request body for `relay pr`
internal/tune/          routing advice from solo baselines
docs/                   learn/ (start here), DESIGN.md, EVALUATION.md, RESILIENCE.md
examples/               keyless demos, configs in examples/configs/, a GitHub Actions workflow
scripts/                validate_agentspec.py (Oracle's SDK on the export), check_docs.py
```

`internal/pipeline/doc.go` and `internal/eval/doc.go` map each file to its stage.

## Testing

```sh
make check     # gofmt, go vet, go test -race -cover
make lint      # staticcheck (all checks), errcheck, govulncheck, complexity budget, doc references
```

Both run in CI. Lint is clean:
- staticcheck runs with every check enabled;
- errcheck allows no unchecked errors, and deliberate ignores are written as `_ =` with a reason;
- govulncheck finds no known vulnerabilities on the pinned toolchain;
- no non-test function exceeds a cyclomatic complexity of 15;
- every file, function and test the docs mention exists (`scripts/check_docs.py`).

There are 109 tests, all run under the race detector. Coverage is 72–98% per internal package. The CLI is tested end to end by building the binary and running it.
- **Pipeline tests:** run on real git repositories with scripted agents.
- **Harness tests:** a purpose-built repository whose history covers every mining rule: a new function, a bug fix, a flaky test, docs-only, tests-only and no-op commits. Adversarial solvers rewrite hidden tests, delete tests, introduce regressions, and try to read the fix from git history.
- **Chaos tests:** take down each role on purpose.
- **OpenAI adapter and GitHub client:** tested against fake servers that speak the real wire formats.
- **MCP server:** tested in memory and over stdio against the built binary, with the official Go SDK client.
- **Interruption:** a binary test sends Ctrl-C mid-run, then resumes and checks only unfinished work is redone.

The tests caught five real bugs, all now fixed and covered by regression tests:
- relay reported success when a planned task never landed;
- relay accepted an agent that "succeeded" without changing anything;
- parallel workers occasionally failed to start, because concurrent `git worktree` calls collided on git's lock files;
- a task cut off by Ctrl-C was recorded as failed, so resume would have skipped it;
- cancelling a CLI agent left its child processes holding the output pipe, which hung shutdown for seconds. See [docs/DESIGN.md](docs/DESIGN.md#bugs-the-evaluation-found).

## Docs

- [DESIGN.md](docs/DESIGN.md): architecture and the reasoning behind each decision
- [EVALUATION.md](docs/EVALUATION.md): how tasks are mined and graded, and how to read the report
- [RESILIENCE.md](docs/RESILIENCE.md): failure handling, chaos scenarios and the safety invariant

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
