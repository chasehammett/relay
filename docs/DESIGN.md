# relay: design

This document explains how relay is built and why. Each decision lists the alternative considered and the trade-off accepted.

## Problem

Cheap coding models, such as Amazon Ergo at $1/$3 per million input/output tokens, are good enough for well-scoped tasks but weaker on first attempts and long tasks. Frontier models plan and review better but cost far more. The useful shape is a pipeline:

- a strong model plans and reviews,
- a cheap model does most of the typing,
- something objective decides what is correct.

Building that pipeline is the easy part. The hard part is knowing whether it works: whether the orchestration resolves more real tasks per dollar than one strong agent, and what happens when an agent in the middle of it fails. relay is built around both questions.

## Goals and non-goals

Goals:
- **Agent-agnostic.** Any agent fills any role through one small interface.
- **Deterministic referee.** Correctness is decided by the project's own build and tests, not by a model's opinion.
- **Safe workspace.** The user's checkout is never modified. Output lands on a branch to review.
- **Measured.** The claim "the orchestration helps" is tested on hidden tests, with baselines, ablations and statistics.
- **Resilient.** Agent failures are absorbed where possible, and they never become a reported success.
- **Standard.** Traces, workflow description and benchmark formats follow existing standards so other tools can read them.

Non-goals (for now):
- A hosted service, UI, or multi-machine scheduling.
- Sandboxing CLI agents. That is the agent's job (Claude Code permission modes, Codex sandboxing). relay sandboxes only the tools it provides itself.
- Model-driven merge-conflict resolution.

## Architecture

```
goal ──► Planner ──► Plan (tasks + dependencies, validated)
                        │
                        ▼  waves (topological layers)
              ┌──────────────────────────────┐
              │ per task, in parallel        │
              │ worktree from integration tip│
              │ worker → gates → retry       │
              │ ... → escalation             │
              │ commit → merge               │
              └──────────────────────────────┘
                        │
                        ▼
           gates on merged result + Verifier
                        │
   pass (all tasks landed) ◄──┴──► issues + unlanded tasks → next round

every agent call ─► retries with backoff ─► fallback agent ─► circuit breaker
```

| package | responsibility |
|---|---|
| `pipeline` | planning, wave scheduling, worker routing, the attempt ladder, verification rounds, resilience, tracing |
| `agent` | the `Agent` interface; CLI, Bedrock and OpenAI-compatible adapters; the shared, confined tool loop |
| `workspace` | git worktrees, commits, merges into the integration branch, cleanup |
| `gates` | running build/test/lint commands |
| `config` | `relay.json` schema, defaults, validation, agent construction |
| `eval` | the evaluation harness: mining, grading, solvers, chaos, statistics, report |
| `telemetry` | OpenTelemetry setup and attribute names |
| `agentspec` | export to Oracle's Open Agent Specification |
| `ledger` | append-only JSONL record of every agent call |

## Decisions

### 1. Gates decide, models advise

A task passes only when the configured gate commands exit 0 in its worktree. The verifier runs after the gates and sees their results.

*Alternative:* let a model judge alone. Rejected because models confidently approve broken code, and a cheap model in a retry loop will eventually talk its way past a lenient judge.

### 2. What "passed" means

relay reports a run as passed only when all four hold:
1. the gates pass on the merged result;
2. the verifier passes;
3. every planned task in the final round landed;
4. the change is not empty.

Points 3 and 4 were added after the evaluation harness caught relay passing runs that violated them (see [Bugs the evaluation found](#bugs-the-evaluation-found)). The verifier and the gates only see what was merged. They cannot notice work that is missing.

### 3. One git worktree per task, one integration branch per run

Each task gets a fresh worktree branched from the current integration tip. Passing work is committed there and merged with `--no-ff`, so every task is one reviewable merge. The user's branch and working tree are never touched. `.relay/` goes in `.git/info/exclude`. A dirty tree is refused, because relay starts from `HEAD`.

### 4. Waves instead of a free-running scheduler

Tasks are grouped into topological layers (Kahn's algorithm). Each layer runs in parallel, and the next layer branches from a tip that contains everything before it. A free-running scheduler would be slightly faster, but each task's base commit would depend on timing, and runs would stop being reproducible.

### 5. Attempt ladder, then escalation

A failing attempt's gate output goes to the next attempt in the same worktree, so the agent fixes forward. After `max_attempts` the task moves to the escalation agent. Workers are told not to weaken tests. **An attempt that changes nothing counts as a failed attempt.** An agent that reports success without doing anything is a silent failure, and silent failures are the most dangerous kind.

### 6. Merge conflicts: redo once on the new tip

On conflict, relay aborts the merge and redoes the task once from the updated integration tip. Asking a model to resolve conflict markers is a harder task that is easy to get subtly wrong.

### 7. Verification rounds

Verifier issues and unlanded tasks become the next round's tasks. Gate failures become tasks too when the verifier did not list them. Fix tasks run in sequence, because they usually touch the same code.

### 8. Resilience on every agent call

Retries with exponential backoff and jitter, then the agent's configured fallback, then a per-agent circuit breaker. See [RESILIENCE.md](RESILIENCE.md). The attempt ladder and the resilience layer handle different failures. Resilience absorbs *infrastructure* failures: crashes, timeouts, 5xx. The ladder absorbs *quality* failures: the agent answered, but the gates rejected the work.

### 9. Worker pools and routing

The worker role can be a pool of models:
- **Round robin.** Tasks are spread across the pool in plan order. Assignment happens before tasks start in parallel, so the same plan always gives the same assignment.
- **Rotation.** With `rotate_on_retry`, each retry goes to the next pool member. Different models fail differently, so a second model often lands what the first was stuck on.
- **Difficulty routes.** The planner tags each task easy, medium or hard, and `by_difficulty` sends a tier straight to a specific agent. Without routes, the strong model is only reached through escalation, after the cheap model has already failed.

None of this is assumed to help. `-ablate` adds `-single-worker`, `-no-rotation` and `-no-routing` variants, so the report shows each one's effect on hidden tests.

### 10. Agent-agnostic by a one-method interface

```go
type Agent interface {
    Name() string
    Run(ctx context.Context, req Request) (Result, error)
}
```

- **CLI adapter.** Runs any headless agent. `{prompt}` is substituted only as a whole argv element, so prompt text can never reach a shell.
- **Bedrock adapter.** Runs any Converse model.
- **OpenAI-compatible adapter.** Runs any Chat Completions server. It uses plain HTTP, with no SDK, so OpenAI, OpenRouter, Groq and local Ollama or vLLM all work. API keys come from environment variables, never from the config file.

Both API adapters drive the same provider-neutral tool loop (`list_files`, `read_file`, `write_file`, and opt-in `run_command`), confined to the worktree. Absolute paths, `..` escapes and `.git` are rejected. HTTP errors such as 429 or 5xx are returned as errors, so the resilience layer retries them or falls back.

### 11. Structured output with tolerant parsing and one retry

Planner and verifier replies are parsed from the first decodable JSON object, so prose or code fences around the JSON don't matter. Invalid plans are rejected with a specific reason and retried once: empty, duplicate ids, unknown dependencies, cycles, or ids that are not safe as branch names.

### 12. Measure with hidden tests, not with relay's own verdict

The evaluation harness grades relay the way SWE-bench grades any solver. See [EVALUATION.md](EVALUATION.md). Relay's own pass/fail is recorded and scored against the hidden tests: a false accept is relay claiming success on work the maintainers' tests reject. Agreement with hidden tests is a first-class metric.

### 13. Standards over invention

- **Tracing:** OpenTelemetry GenAI agent conventions (`invoke_workflow`, `plan`, `invoke_agent`, with `gen_ai.*` attributes). relay-specific facts use the `relay.*` namespace so they never collide with the standard attributes. The conventions are still in Development status, so the version relay targets is pinned in `telemetry.SemconvVersion`.
- **Workflow description:** Oracle's Open Agent Specification. Settings with no Agent Spec field go in `metadata["relay"]`. Retry settings map onto Agent Spec's own `retry_policy`.
- **Benchmarks:** SWE-bench instance and prediction field names, so datasets and patches move to the official harness unchanged.

### 14. Concurrency

Plain goroutines, a semaphore per wave, a mutex around merges, and a mutex around resilience state. An actor framework, such as Ergo Framework (Erlang/OTP-style supervision for Go), would pay off only if workers moved to separate machines.

### 15. Commits

Commits are authored by the repository's configured git identity, so the developer is the author. One `Agent:` line names the agent that actually did the work, which after a fallback may not be the agent originally asked. There is no shared bot identity and no co-author trailer.

### 16. Checkpoints and resume

After every task and verification round, the report is written to `report.json` through a temporary file and a rename, so an interruption never leaves half a checkpoint. A task cut off by cancellation is recorded as `interrupted`, not `failed`. `relay resume` reopens the run's integration worktree, keeps landed tasks, and runs the rest in their original waves. A task whose dependency failed stays skipped, and its dependents are skipped too. The ledger and trace are reopened in append mode, so the budget counts what the run already spent. CLI agents run in their own process group, and cancelling kills the whole group, so an agent's children cannot keep the run alive.

### 17. Scoped gates

A gate with `scope: "changed"` sees only the task's own changes: `{packages}` expands to the Go packages containing changed files, `{files}` to the files themselves, and a gate with nothing in scope is skipped. Scoping is for speed on attempts only. The merged result is always gated in full, so a task cannot pass by breaking code it did not touch.

### 18. Tools around the pipeline

- **`relay doctor`** fails fast on what would otherwise fail ten minutes into a run: not a repository, no git identity, a missing CLI, a placeholder Bedrock model ID, missing credentials, an OpenAI-compatible endpoint that rejects the key. Every check takes injected lookups, so it is tested without a network.
- **`relay view`** reads only what a run already wrote (trace, ledger, report) and renders one static HTML file with no scripts or external assets, so it opens anywhere and can be attached to a PR. Goal text is escaped by `html/template`.
- **`relay pr`** pushes the integration branch as `relay/<run-id>` and opens a pull request through the REST API. A run that did not pass is opened as a draft. The body is built from the report and carries no tool footer.
- **`relay mcp`** exposes relay to other agents through the official MCP Go SDK. The repository and config are fixed when the server starts, so a client cannot point relay elsewhere. Runs take minutes, longer than a tool call should block, so `relay_run` starts the run in the background and `relay_status` reads its checkpoint. One run at a time, because a run owns the repository's worktrees.
- **`relay tune`** turns solo baselines into routing advice (see the README). It never changes a config in place: it writes a new file, and only after that file loads and validates.

## Bugs the evaluation found

None of these were caught by the original unit tests. The first two were caught by tests written for the evaluation and chaos harness, the third by the routing tests running under the race detector at full load, the last two by the interruption tests. All are fixed, and all have regression tests.

1. **Unlanded tasks were ignored.** One task failed every attempt. The untouched code still built, and a lenient verifier approved it, so relay reported success. The fix: every planned task must land before a run can pass. Unlanded tasks are requeued in the next round. (`TestVerifierPassDoesNotHideUnlandedTask`)
2. **Silent no-ops counted as done.** A worker that returned success without editing anything was recorded as "landed, no changes needed". The fix: a no-change attempt is a failed attempt, so it is retried and escalated, and an empty change can never pass. (`TestSilentNoopWorkerNeverPasses`, chaos scenario `worker-noop`)
3. **Parallel worktree creation raced.** `git worktree add` and `remove` take lock files in the shared repository. With several workers starting at once, some calls failed at random, the task never started, and it was requeued, sometimes on a different worker. It appeared as an intermittent routing test failure under load. The fix: every operation that changes git metadata goes through one mutex in `workspace.Repo`. These take milliseconds; agents still run in parallel. (`TestConcurrentWorktrees`)
4. **Interrupted tasks looked failed.** Ctrl-C during a task recorded it as failed, and resume skips failed tasks and their dependents. The fix: a task cancelled before it merged is `interrupted`, and resume runs it again. (`TestResumeAfterInterruption`, `TestCtrlCThenResume`)
5. **Cancelled agents left children behind.** Killing a CLI agent killed only the agent, not the processes it started, and those still held its output pipe, so shutdown waited about seven seconds. The fix: each CLI agent gets its own process group, cancellation kills the group, and a two-second `WaitDelay` caps the wait. (`TestCLICancelKillsChildren`)

## Configuration reference

| key | default | meaning |
|---|---|---|
| `agents.<name>.type` | | `cli`, `bedrock`, `openai` or `anthropic` |
| `command`, `stdin`, `env` | | CLI agent; `./` paths resolve against the config file |
| `timeout_minutes` | 30 | wall-clock limit on one call, for every agent type |
| `model_id`, `region`, `profile`, `max_turns`, `max_tokens`, `allow_shell`, `price_*_per_mtok` | | Bedrock agent |
| `shell_env` | none | extra environment variables `run_command` may see; by default only PATH, HOME, locale, proxy and toolchain variables |
| `model_id`, `base_url`, `api_key_env`, `provider`, `headers`, plus the tool and price fields | `base_url` defaults to OpenAI; `api_key_env` defaults to `OPENAI_API_KEY` there | OpenAI-compatible agent |
| `harness`, `context_tokens`, `max_checks` | `relay`, 32768 (128000 Bedrock), 2 | the agent loop for an `openai` agent, the model's window, in-loop check runs; see [HARNESS.md](HARNESS.md) |
| `model_id`, `base_url`, `api_key_env`, `headers`, `max_tokens`, plus the tool and price fields | `base_url` defaults to Anthropic; `api_key_env` defaults to `ANTHROPIC_API_KEY` there; `max_tokens` 8192 | Anthropic Messages API agent |
| `max_concurrency` | none | calls to this agent in flight at once, across every role and station |
| `routing.pool` | `[roles.worker]` | workers to spread tasks across |
| `routing.rotate_on_retry` | false | each retry goes to the next pool member |
| `routing.by_difficulty` | none | `{"hard": "agent"}`; levels are easy, medium, hard |
| `roles.planner` / `worker` / `verifier` | required | which agent fills each role |
| `roles.escalation` | none | stronger agent after the worker gives up |
| `gates[]` | none | `{name, run, timeout_minutes, scope}`; all must exit 0 |
| `gates[].scope` | full | `changed` runs the gate on the task's changes only (`{packages}`, `{files}`); the merged result is always gated in full |
| `agents.<name>.output` | text | `claude-json` reads Claude Code's `--output-format json` reply, including its cost and tokens |
| `max_attempts` | 3 | worker attempts per task |
| `escalation_attempts` | 1 if escalation is set | escalation attempts per task |
| `parallel` | 3 | concurrent workers per wave |
| `max_rounds` | 2 | verify → fix cycles |
| `budget_usd` | none | stop when metered spend reaches this |
| `resilience.call_retries` | 2 | extra tries for a failed agent call; 0 disables |
| `resilience.backoff_seconds` | 2 | first retry delay; doubles each retry, plus up to 50% jitter |
| `resilience.max_backoff_seconds` | 60 | cap on any one retry delay, `Retry-After` included |
| `resilience.breaker_threshold` | 3 | consecutive failures that take an agent out of the run; plain failures must span two tasks |
| `max_tasks` | 30 | largest plan accepted; a bigger one goes back to the planner |
| `max_fix_tasks` | 10 | fix tasks per verifier round; further issues fold into the last |
| `resilience.fallbacks` | none | `{"agent": "fallback-agent"}`; chains are followed and cycles rejected |

### 19. Correctness after the independent review

The review is in [FINDINGS.md](FINDINGS.md). The design changes it led to:

- **Git is the source of truth for what landed.** Merge commits carry a `Relay-Task: <round>/<id>` trailer. Resume reads them, because a checkpoint can lag behind a merge and a commit cannot.
- **A task's change must survive its wave.** Tasks in one wave are independent, so none should remove another's lines. After each wave, each merged task's added lines are looked for at the integration tip, and a task whose change is gone is redone.
- **Errors are classified before they are retried** (retryable or not; transport or not), and the breaker counts transport failures, not hard tasks.
- **Limits hold inside a call:** a timeout for every agent type, and the budget after every model turn.
- **Explicit state.** Run and task states have a transition table (`internal/pipeline/state.go`). Every change goes to `events.jsonl` with run, trace and span ids, and every test fails on an illegal transition.
- **Record and replay.** A recorded run (`-record`) holds each call's result and the git patch it made. Replay (`-replay`) needs no agents, so a real run becomes an offline regression test.
- **Untrusted text.** Worker-written text reaches the verifier labelled as untrusted. Long diffs are shortened per file, not cut at the end. Secret values from the environment are masked in every file relay writes and every retry prompt.

### 20. The software factory is a layer, not a rewrite

The factory (`internal/factory/`) runs work items through stations. One station kind, `relay`, is the whole existing pipeline, unchanged. The other kinds stay small on purpose: one agent call, one shell command, or one human decision. Five choices:
- **Items as files.** Items are JSON files under `.relay/factory/`, with a lock file instead of a database, so the factory adds no dependency and a crash loses at most the station that was running. A running item is put back in the queue on restart.
- **Failures are data.** A station's failure is the feedback for the station it sends the item back to. This is the same loop relay uses inside a run (gate output into the retry prompt), one level up.
- **Errors are not failures.** A crashed agent or a missing verdict is retried and never counted as the work failing. A missing verdict is never a pass.
- **The cascade is per visit.** It is not per task difficulty: the cheapest model gets the first attempt, and a rejection is the evidence that a stronger one is needed. This is FrugalGPT's cascade with the downstream station as the scorer.
- **Shared limits.** Concurrency limits belong to agents, not stations, because the scarce resource is the model server. One shared `Builder` (`internal/config/build.go`) gives every role and station that names an agent the same instance and the same limit.

The workspace's git lock moved from one run to the whole repository (`rootLock` in `internal/workspace/repo.go`), because the factory runs several items' pipelines on one checkout at once.

### 21. One harness for every API model

Before, the Bedrock and OpenAI adapters each had their own tool loop. Now there is one (`run` in `internal/agent/harness.go`), and an adapter only translates a turn. Every improvement therefore reaches every provider, and the loop can be tested without any API (`TestHarnessRecoversAndFinishes` drives it with a scripted model). Four choices:
- **Repair is narrow on purpose.** Text is only taken as a tool call when it names a real tool, so a JSON answer from the planner or verifier is never mistaken for one. A repaired call is counted, so the stats show how often a model needed it.
- **Compaction keeps the structure.** Eliding output in place keeps every call paired with its result, which every provider requires. Summarizing is the second resort, and dropping old exchanges the third.
- **The in-loop check is advice.** The pipeline runs the gates again after the call, and only that run decides. A harness bug can cost time but can never land bad work.
- **Other harnesses are CLI agents.** Claude Code and Codex on a local model are CLI agents with generated commands and environment. The model server is unchanged, and cost comes from relay's own prices.

### 22. The line is a graph, and it remembers

Graph engineering, as the term was used through 2026, means designing an agent system's topology as an explicit artifact (agents, deterministic checks, humans as nodes; the allowed transitions as edges) instead of letting one loop decide everything. The factory already was that: stations are nodes and `on_fail` edges are conditional transitions. This release makes it inspectable and adds the two patterns the line lacked:
- **The graph is checked.** `Lint` in `internal/config/factory_graph.go` finds topologies that run but defeat their purpose, such as a rework loop that skips the build. It is advice, not validation, because each shape can be intended.
- **Fan-out and fan-in.** A panel is a parallel fan-out to several agents with a quorum as the join. Errors are not votes, so a flaky panelist cannot turn into a pass.
- **Memory across items.** Lessons are the line's own durable state. Feedback used to reach only the item it was about; now the reasons reach the station for the next item too. They are kept as data and shown in the prompt after the playbook, never written into the playbook, so a bad lesson is visible and drops off the end of the list.
- **The vault is a projection.** The ICM vault is derived from the store, never read back. It can be wrong only until the next write, and deleting it loses nothing.

## Known limitations

- The factory has one operator token and one process per line; see [FACTORY.md](FACTORY.md#known-limitations).
- `{packages}` scoping understands Go. Other languages can use `{files}`, or keep gates at full scope.
- relay has not been benchmarked against a single agent with real models. `scripts/benchmark.sh` does that.
- CLI agents other than Claude Code report no cost, so they count as $0 against `budget_usd`. The budget can overshoot by one model turn per call in flight.
- `run_command` is not a sandbox: it runs as you, with a scrubbed environment. CLI agents keep your full environment, because they need their own credentials.
- Whether a real verifier resists prompt injection in agent-written code is untested; the gates on the merged result apply whatever it says.
- On Windows, cancelling an agent does not kill its child processes.
- `relay tune` does not suggest `by_difficulty` routes: solo baselines have no planner difficulty tags. Use `-ablate` for that.
- The MCP server runs one relay run at a time.
- The mining test parser understands `go test -json`. Other languages use the whole-suite `exit` parser, which is coarser.
- Agent CLI flags were checked against installed versions (Claude Code 2.1.334, Codex 0.173.0, OpenCode 1.19.6): each parses its flags, runs headless in a git worktree, and exits non-zero when not logged in, so relay retries or falls back. Codex dropped `--full-auto`; relay's example uses `--sandbox workspace-write`. These CLIs change often, so recheck after upgrading.
