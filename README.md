<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/relay-lockup.svg">
  <img src="docs/brand/relay-lockup-light.svg" alt="relay" width="420">
</picture>

# relay

**Multi-agent orchestration for coding agents, measured against hidden tests.**

relay runs a planner, parallel workers and a verifier over any mix of coding agents and models:
- coding CLIs: Claude Code, Codex, OpenCode
- any model on Amazon Bedrock, including Ergo
- any OpenAI-compatible API: OpenAI, OpenRouter, Groq, or local Ollama and vLLM
- the Anthropic Messages API, with an API key straight from Anthropic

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

**Status.** An independent review in December 2026 attacked relay as a distributed system. It caused every failure for real and mutation-tested the suite. It found two cases that reported a wrong pass and eleven other problems. All are fixed, each with a test that reproduces it. The review, the fixes and what is still open are in [docs/FINDINGS.md](docs/FINDINGS.md). relay has **not yet** been benchmarked against a single agent with real models; [`scripts/benchmark.sh`](scripts/benchmark.sh) is how that will be done.

**Harness.** relay has its own agent loop for models reached through an API, built for open-weight models on vLLM or Ollama. It has targeted edits, grep and ranged reads. It repairs tool calls written as text or with broken JSON, keeps long tasks inside the context window, and runs your gates before the model is allowed to finish. On eight scripted open-model failure modes it passes 8 of 8; relay 0.1's loop passed 1. `relay agent` runs it in your checkout like Claude Code, and any open model can also be driven by Claude Code or Codex instead. See [docs/HARNESS.md](docs/HARNESS.md).

**Software factory.** relay also runs as a line. A queue of work items goes through stations you define: brief, spec, plan review, a human check, a relay build, review, QA and ship. Each station has its own model, and reworks go to stronger ones. It runs on open-weight models on your own GPU or a VPS, with a web control panel or a desktop window. See [The software factory](#the-software-factory).

**New to relay?** Start with the guide in [`docs/learn/`](docs/learn/README.md). It goes from "what is a coding agent?" to running, changing and measuring relay, in eight short pages with exercises.

## Three things it does

**1. Orchestrate.** A strong model plans and reviews; cheaper models do most of the implementation; your build and test commands decide what passes. Tasks run in dependency waves, each in its own git worktree, and merge into one integration branch. Your checkout is never touched.

Workers can be a **pool** of models:
- tasks are spread across the pool
- a retry can go to a different model
- tasks the planner marks hard go straight to a stronger one

**2. Measure.** `relay mine` turns a repository's git history into tasks with hidden tests, using SWE-bench's construction and grading rules. `relay eval` runs relay, each feature switched off (ablations), single-agent baselines, and chaos scenarios on the same tasks, then reports resolve rates with confidence intervals, cost per resolved task, paired significance tests, and how often relay's own verdict was wrong.

**3. Survive failures.** Failures are handled at several levels:
- **Retries.** Errors are classified: a 429 or a timeout is retried with capped, jittered backoff that honours `Retry-After`; a 401 goes straight to the fallback agent.
- **Breaker.** A per-agent circuit breaker takes a dead endpoint out of the run without punishing an agent for one hard task.
- **Limits.** Every call has a time limit. The budget is checked on every model turn, counting calls still in flight.
- **Crashes.** After a crash, `relay resume` reads git to see which tasks already merged, so none is applied twice.
- **Merges.** A merge that would overwrite another task's change is caught and redone.

Chaos scenarios break each role on purpose and check the one invariant that matters: **a failure never turns into a reported success.**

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

## The software factory

![The control panel working: live tool calls on each card, the floor activity feed, reviews sending builds back](docs/img/factory-live.gif)

```sh
relay setup -write        # pick open-weight models that fit this machine (vLLM on NVIDIA, else Ollama) and wire them in
relay serve               # the line plus the control panel at http://127.0.0.1:7070
relay factory add "Add rate limiting to /login"
```

- **Blueprint.** The stations live in `relay.json`. Each one is an agent call with a playbook, a full relay build, a shell gate, or a human approval. The default follows zstack's route for large work and reads its playbooks from your zstack checkout. Built-in playbooks fill any gaps.
- **Per-station models and a cascade.** A cheap model takes each station's first visit. When a later station sends an item back, the rework goes to the next model in the cascade, with the rejection as feedback.
- **Review panels.** A station can be worked by several agents at once, each in its own checkout, with their verdicts combined by a quorum (all, majority or any). Different models catch different problems; the rework gets every failing reviewer's points.
- **Lessons.** With `"lessons": true`, every rework records the reviewer's specific points against the station the item went back to. That station reads the recent ones before its next item, so a mistake the line was told about once is not paid for again.
- **The blueprint is a graph.** `relay factory graph` draws it as Mermaid or Graphviz. `relay factory lint` warns about shapes that run but probably are not what you meant: a station that can fail with nowhere to send the item, a rework loop that skips the build, a line with nothing that writes code.
- **Flow control.** Each station has a WIP limit. Failed items in a row stop the line (an andon) before they burn through the queue. Any agent can carry a `max_concurrency` limit that matches its server's slots, which keeps a local vLLM or Ollama batch full.
- **Your own hardware.** `relay setup` writes the vLLM compose file or the Ollama settings. Prompts put each station's fixed text first, so vLLM's prefix cache serves it across items.
- **129 skills built in.** gstack, pstack, astack, mstack, zstack's router and ICM Architect ship in the binary. Put any of them on a station from the Skills page, next to your own.
- **GitHub and GitLab.** Queue open issues, or have relay pick up the ones you label, and send finished work back as a pull or merge request.
- **Workflows.** Add test, coverage, lint and security stations with one click, write a CI file for hosted or self-hosted runners, and have the line wait for CI and merge.
- **A vault you can open in Obsidian.** The line writes itself out to `.relay/vault` as an ICM workspace: plain Markdown with properties and `[[wikilinks]]`, a catalog note per folder, stations numbered in order, and each item's documents numbered in the order they were made. A person can browse it in Obsidian's graph view; an agent with no memory of the run can open `AGENTS.md` and walk it.
- **Panel.** The panel has seven pages:
  - **Line**: the board, with live tool calls on every card and a floor activity feed.
  - **Item**: the history, rendered documents, the diff, and a live log.
  - **Console**: run one agent on one task and watch the harness work, on its own branch.
  - **Files**: the vault and the repository in an Obsidian-style explorer, with tabs, a reading view (properties, callouts, tasks, wikilinks, `![[embeds]]`), hover previews, full-text search with matching lines, a tags pane, bookmarks, an outline, backlinks and a local graph. Only files git shows are served, so an ignored `.env` never leaves the machine.
  - **Graph**: a force-directed graph of the line (stations, agents, items and the files they changed), of the notes and their links, or of the folder structure. Whatever is being worked on glows, with light running along the links that carry it. Hover a node to open it; zoom out for a summary of each region, zoom in for a card on every node.
  - **Blueprint**: a diagram, the lint, and an editor.
  - **Models** and **Stats**: per station, model and harness, including how often a pass was later sent back, and the lessons.

  <kbd>⌘K</kbd> opens a command palette, <kbd>⌘O</kbd> a quick switcher over every file and <kbd>⌘⇧F</kbd> search. The panel uses Obsidian's palette by default (the first amber look is a theme in the palette) and follows your system's light mode. It binds to loopback by default; anywhere else it requires a token. The [desktop app](docs/FACTORY.md#desktop-app) for macOS, Windows and Linux opens the same panel in a native window.

The keyless demo runs the whole line against a scripted open model behind an OpenAI-compatible API, so every station goes through relay's harness: `sh examples/factory-demo/demo.sh`. Details are in [docs/FACTORY.md](docs/FACTORY.md), and the model catalog, with sources, is in [docs/MODELS.md](docs/MODELS.md).

## Use it

Download the desktop app or the command-line binary from [Releases](https://github.com/chasehammett/relay/releases): a `.dmg` for macOS, a setup `.exe` for Windows, and a `.tar.gz` for Linux (see [Desktop app](docs/FACTORY.md#desktop-app)). Or build the command:

```sh
go install github.com/chasehammett/relay/cmd/relay@latest
relay version
```

Then, in your repository:

```sh
relay init                                   # writes relay.json (planner Claude Code, worker Ergo on Bedrock)
relay doctor                                 # checks git, every agent's binary or credentials, gates, budget
relay agent "add rate limiting to /login"    # one agent in this checkout, through relay's harness
relay plan "add rate limiting to /login"     # see the plan only
relay run  "add rate limiting to /login"     # plan, implement, verify (-record calls.jsonl to keep it)
relay view <run-id> -open                    # HTML timeline: every call, retry, fallback and gate, with cost
relay pr   <run-id>                          # push the result and open a GitHub pull request
```

- **Interrupted, or crashed?** Ctrl-C stops cleanly (agent processes included). A checkpoint is written after every task. `relay resume <run-id>` keeps what landed, checking git itself in case relay was killed between a merge and its checkpoint, and redoes only the rest.
- **Cost.** Bedrock and OpenAI-compatible agents are metered from token usage and checked against `budget_usd` after every model turn. Claude Code is metered when its agent sets `"output": "claude-json"` (the default from `relay init`); other CLI agents count as $0.
- **What happened.** `.relay/runs/<id>/` holds `events.jsonl` (every run and task state change), `ledger.jsonl` (every agent call: tokens, cost, duration) and `trace.jsonl` (OpenTelemetry spans), all joined by run, trace and span ids.
- **Replay.** `relay run -record calls.jsonl` saves every agent call and the change it made. `relay run -replay calls.jsonl` plays the run back offline, with no agents, keys or network, so a real run becomes a regression test.
- **Faster gates.** A gate with `"scope": "changed"` runs only on what the task touched: `{packages}` becomes the changed Go packages and `{files}` the changed files. The merged result is always checked with the full gate.
- **Pull requests.** `relay pr` uses `GITHUB_TOKEN`, `GH_TOKEN` or your `gh` login. A run that did not pass verification opens as a draft. [`examples/github-actions/relay-on-label.yml`](examples/github-actions/relay-on-label.yml) runs relay on any issue labelled `relay` and opens the PR.

**Experimental.** The tools below work and are tested, but they are frozen until the benchmark exists, because they add surface without strengthening the central claim: `relay mcp`, `relay tune`, `relay spec` and the issue-label workflow.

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
| `anthropic` | the Anthropic Messages API (Claude with an API key), or any server that speaks it, with relay's tools | `ANTHROPIC_API_KEY`, or `api_key_env` |
| `openai` | any Chat Completions server (OpenAI, OpenRouter, Groq, Together, Ollama, vLLM, ...) with the same tools; `"harness": "claude-code"` or `"codex"` drives the same model with that CLI instead | read from an environment variable, never from the file |

```jsonc
"routing": {
  "pool": ["ergo", "kimi", "codex"],       // spread tasks across these, round robin in plan order
  "rotate_on_retry": true,                 // a retry goes to the next model in the pool
  "by_difficulty": { "hard": "claude" }    // the planner tags each task easy, medium or hard
}
```

Ready-made setups are in [`examples/configs/`](examples/configs): mixed CLI and Bedrock (`multi-model.json`), hosted OpenAI-compatible APIs (`openai-compatible.json`), fully local through Ollama (`local-only.json`), and a factory that mixes a local model, Claude through the Anthropic API and GPT in one line (`mixed-factory.json`). To compare models head to head on your own tasks, run one config per model:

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
                "price_in_per_mtok": 1.0, "price_out_per_mtok": 3.0, "timeout_minutes": 30 }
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
- Bedrock and OpenAI-compatible agents get file tools confined to their checkout (symlinks included). `"allow_shell": true` adds a `run_command` tool. It sees only PATH, HOME, locale, proxy and toolchain variables (plus any listed in `shell_env`), never your API keys. It is still not a sandbox: it runs as you, so use a container for repositories you do not trust.
- CLI agents run as you, with your environment. Their own permission mode is their safety.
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
internal/agent/         Agent interface; relay's harness (loop, tools, repair, context); CLI, Bedrock, OpenAI-compatible and Anthropic adapters
internal/eval/          evaluation harness: mining, grading, solvers, chaos, statistics, report
internal/workspace/     git worktrees and the integration branch
internal/gates/         build/test/lint runner
internal/config/        relay.json schema, validation, agent construction
internal/telemetry/     OpenTelemetry setup and attribute names
internal/agentspec/     Oracle Agent Spec export
internal/ledger/        per-call cost and outcome ledger
internal/doctor/        preflight checks behind `relay doctor`
internal/view/          trace + ledger + report into the HTML run timeline
internal/workflows/     ready-made stations and CI files for a repository
internal/forge/         GitHub and GitLab: issues in, pull and merge requests out
internal/skills/        the bundled skill packs and the skill library
internal/tune/          routing advice from solo baselines
internal/redact/        masks secret values before anything is written or sent
internal/factory/       the software factory: work items, stations, panels, lessons, the vault, foreman, playbooks, stats
internal/models/        hardware detection, the open-weight model catalog, vLLM and Ollama setup
internal/server/        the control panel: JSON API, explorer and graphs, and the embedded web UI (ui/)
internal/notes/         reads Markdown the way Obsidian does: properties, tags, wikilinks, link resolution
docs/                   learn/ (start here), DESIGN.md, HARNESS.md, FACTORY.md, SIMULATION.md, MODELS.md, EVALUATION.md, RESILIENCE.md, FINDINGS.md
examples/               keyless demos (script-agents, eval-demo, factory-demo, fakemodel), the multi-agent simulation (sim), configs, a GitHub Actions workflow
scripts/                benchmark.sh, recorded-run.sh, validate_agentspec.py, check_docs.py
```

`internal/pipeline/doc.go` and `internal/eval/doc.go` map each file to its stage.

## Testing

```sh
make check     # gofmt, go vet, go test -race -cover
make lint      # staticcheck (all checks), errcheck, govulncheck, complexity budget, doc references
make sim       # 22 multi-agent factory scenarios against scripted model personas
```

Both run in CI. Lint is clean:
- staticcheck runs with every check enabled;
- errcheck allows no unchecked errors, and deliberate ignores are written as `_ =` with a reason;
- govulncheck finds no known vulnerabilities on the pinned toolchain;
- no non-test function exceeds a cyclomatic complexity of 15;
- every file, function and test the docs mention exists (`scripts/check_docs.py`).

There are 211 tests, all run under the race detector. Coverage is 55–98% per internal package. The CLI is tested end to end by building the binary and running it.
- **Pipeline tests:** run on real git repositories with scripted agents.
- **Harness tests:** a purpose-built repository whose history covers every mining rule: a new function, a bug fix, a flaky test, docs-only, tests-only and no-op commits. Adversarial solvers rewrite hidden tests, delete tests, introduce regressions, and try to read the fix from git history.
- **Chaos tests:** take down each role on purpose.
- **OpenAI adapter and GitHub client:** tested against fake servers that speak the real wire formats.
- **Real-world pack:** five projects in Python, JavaScript, Rust, Go and Java, each with a real bug, visible tests and hidden tests, run through a Claude line (Haiku, Sonnet, Opus) or any other config. See [examples/realworld](examples/realworld/README.md).
- **Multi-agent simulation:** 22 scenarios drive the real binary through factory lines with many agents at once, building a Go module whose tests run at every gate. Scripted personas speak both the OpenAI and Anthropic APIs, write tool calls in every sloppy format, error, rate-limit, die, review leniently or strictly, forget verdicts, and write code that fails its tests. The scenarios cover tests caught and fixed inside a call, bad code blocked, cascades, panels under each quorum, fallbacks, the andon, load under concurrency caps, and compaction. The first run found five bugs, now fixed. Every shipped branch is then checked out and tested again without trusting relay. See [docs/SIMULATION.md](docs/SIMULATION.md).
- **Harness:** eight open-model failure modes over HTTP (all pass; relay 0.1 passed one), repair rules, compaction that never sends a turn over the window, and checks inside the loop. `relay agent` is tested on the built binary.
- **Factory:** the whole line, rework through the cascade, the andon, WIP limits, cancellation and crash recovery, on real git repositories, with the real pipeline as a station. Panels under each quorum, a panelist that errors, lessons reaching the next item, and a vault whose every wikilink resolves. The panel's API is tested over HTTP, including token checks, config edits that must validate before they write, and an explorer that will not serve an ignored `.env`, a path with `../` or a symlink out of the checkout.
- **MCP server:** tested in memory and over stdio against the built binary, with the official Go SDK client.
- **Interruption and crashes:** a binary test sends Ctrl-C mid-run and resumes; another simulates a kill between a merge and its checkpoint and checks the task is not applied twice.
- **State machine:** every pipeline test fails on an illegal run or task state transition.
- **Mutation testing:** 36 deliberate breaks of the orchestration logic, one at a time; the suite catches 35, and the last is provably equivalent. See [docs/FINDINGS.md](docs/FINDINGS.md#mutation-testing).

Bugs found and fixed:
- **During development:** relay accepted a "success" that changed nothing; parallel `git worktree` calls collided on git's lock files; a task cut off by Ctrl-C was recorded as failed; a cancelled CLI agent's children held its output pipe open. See [docs/DESIGN.md](docs/DESIGN.md#bugs-the-evaluation-found).
- **By the independent review:** a merge conflict that silently overwrote another task's change; a crash between a merge and its checkpoint that made resume apply a task twice; time limits, budgets and backoff that did not hold; a sandbox escape through symlinks; secrets in logs. Each now has a test that reproduces it. See [docs/FINDINGS.md](docs/FINDINGS.md).

## Docs

- [DESIGN.md](docs/DESIGN.md): architecture and the reasoning behind each decision
- [HARNESS.md](docs/HARNESS.md): relay's agent loop, what it repairs, other harnesses on the same model, `relay agent`
- [FACTORY.md](docs/FACTORY.md): the software factory, the control panel, the desktop app, and running on your own hardware
- [SIMULATION.md](docs/SIMULATION.md): 22 multi-agent scenarios against scripted model personas, their results, and the bugs they found
- [MODELS.md](docs/MODELS.md): the open-weight model catalog and where each figure comes from
- [EVALUATION.md](docs/EVALUATION.md): how tasks are mined and graded, and how to read the report
- [RESILIENCE.md](docs/RESILIENCE.md): failure handling, chaos scenarios and the safety invariant
- [FINDINGS.md](docs/FINDINGS.md): the independent review, every finding, its fix and its test

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
