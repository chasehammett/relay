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
| `bench` | the evaluation harness: mining, grading, solvers, chaos, statistics, report |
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

## Bugs the evaluation found

None of these were caught by the original unit tests. The first two were caught by tests written for the evaluation and chaos harness, the third by the routing tests running under the race detector at full load. All are fixed, and all have regression tests.

1. **Unlanded tasks were ignored.** One task failed every attempt. The untouched code still built, and a lenient verifier approved it, so relay reported success. The fix: every planned task must land before a run can pass. Unlanded tasks are requeued in the next round. (`TestVerifierPassDoesNotHideUnlandedTask`)
2. **Silent no-ops counted as done.** A worker that returned success without editing anything was recorded as "landed, no changes needed". The fix: a no-change attempt is a failed attempt, so it is retried and escalated, and an empty change can never pass. (`TestSilentNoopWorkerNeverPasses`, chaos scenario `worker-noop`)
3. **Parallel worktree creation raced.** `git worktree add` and `remove` take lock files in the shared repository. With several workers starting at once, some calls failed at random, the task never started, and it was requeued, sometimes on a different worker. It appeared as an intermittent routing test failure under load. The fix: every operation that changes git metadata goes through one mutex in `workspace.Repo`. These take milliseconds; agents still run in parallel. (`TestConcurrentWorktrees`)

## Configuration reference

| key | default | meaning |
|---|---|---|
| `agents.<name>.type` | | `cli`, `bedrock` or `openai` |
| `command`, `stdin`, `env`, `timeout_minutes` | | CLI agent; `./` paths resolve against the config file |
| `model_id`, `region`, `profile`, `max_turns`, `max_tokens`, `allow_shell`, `price_*_per_mtok` | | Bedrock agent |
| `model_id`, `base_url`, `api_key_env`, `provider`, `headers`, plus the tool and price fields | `base_url` defaults to OpenAI; `api_key_env` defaults to `OPENAI_API_KEY` there | OpenAI-compatible agent |
| `routing.pool` | `[roles.worker]` | workers to spread tasks across |
| `routing.rotate_on_retry` | false | each retry goes to the next pool member |
| `routing.by_difficulty` | none | `{"hard": "agent"}`; levels are easy, medium, hard |
| `roles.planner` / `worker` / `verifier` | required | which agent fills each role |
| `roles.escalation` | none | stronger agent after the worker gives up |
| `gates[]` | none | `{name, run, timeout_minutes}`; all must exit 0 |
| `max_attempts` | 3 | worker attempts per task |
| `escalation_attempts` | 1 if escalation is set | escalation attempts per task |
| `parallel` | 3 | concurrent workers per wave |
| `max_rounds` | 2 | verify → fix cycles |
| `budget_usd` | none | stop when metered spend reaches this |
| `resilience.call_retries` | 2 | extra tries for a failed agent call; 0 disables |
| `resilience.backoff_seconds` | 2 | first retry delay; doubles each retry, plus up to 50% jitter |
| `resilience.breaker_threshold` | 3 | consecutive failures that take an agent out of the run |
| `resilience.fallbacks` | none | `{"agent": "fallback-agent"}`; chains are followed and cycles rejected |

## Known limitations

- Gates run in full on every attempt. Per-task gate scoping is the next step.
- An interrupted run cannot be resumed, but its branches remain. `relay eval` itself does resume.
- CLI agent cost is unmetered.
- The mining test parser understands `go test -json`. Other languages use the whole-suite `exit` parser, which is coarser.
- The `codex` and `opencode` presets follow those tools' documented headless modes but have not been run in CI. The `claude -p` flags were checked against the installed CLI.
