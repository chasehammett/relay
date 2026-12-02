# relay: design notes

This document records why relay is built the way it is. Each section states the decision, the alternatives considered, and the trade-off accepted.

## Problem

Cheap coding models are now good enough to do most well-scoped implementation work. Amazon's Ergo, for example, is priced at $1/$3 per million input/output tokens, but its first-attempt accuracy and long-horizon performance trail frontier models. Frontier models plan and review well but cost far more per token.

The useful shape is a pipeline. A strong model plans and reviews, a cheap model does the bulk of the typing, and something objective decides whether the work is correct. relay is that pipeline. It is agent-agnostic, so the cheap and strong slots can be filled by whatever is best this month.

## Goals and non-goals

Goals:
- Any agent can fill any role, behind one small interface.
- Correctness is decided by the project's own build and tests, not by a model's opinion of its own work.
- The user's checkout is never modified. All output lands on a branch to review.
- Every agent call is recorded with time, tokens, and cost, so "is the cheap model actually cheaper per passing task?" is answerable from real data.

Non-goals (for now):
- A hosted service, UI, or multi-machine scheduling.
- Sandboxing CLI agents. That is the agent's job (Claude Code permission modes, Codex sandboxing). relay sandboxes only the tools it provides itself.
- Automatic merge-conflict resolution by a model.

## Architecture

```
goal ──► Planner ──► Plan (tasks + dependencies, validated)
                        │
                        ▼  waves (topological layers)
              ┌──────────────────────────┐
              │  per task, in parallel   │
              │  worktree from integ tip │
              │  worker → gates → retry  │
              │  ... → escalation        │
              │  commit → merge          │
              └──────────────────────────┘
                        │
                        ▼
           gates on merged result + Verifier
                        │
            pass ◄──────┴──────► issues → fix tasks → next round
```

Packages:

| package | responsibility |
|---|---|
| `agent` | The `Agent` interface, the CLI adapter, and the Bedrock adapter with a confined tool loop |
| `config` | `relay.json` schema, defaults, validation, and agent construction |
| `workspace` | Git worktrees, commits, merges into the integration branch, cleanup |
| `gates` | Running build/test/lint commands and formatting failures for prompts |
| `pipeline` | Planning, wave scheduling, the retry/escalation ladder, verification rounds |
| `ledger` | Append-only JSONL record of every agent call, plus a summary |

## Decisions

### 1. Gates decide, models advise

A task passes only when the configured gate commands exit 0 in its worktree. The verifier model runs after the gates and sees their results. A run counts as passed only if both the gates and the verifier agree.

*Alternative:* let the verifier model judge alone. Rejected because models confidently approve broken code, and a cheap model in a retry loop will eventually talk its way past a lenient judge. Deterministic gates are the part of the system that cannot be argued with.

*Cost:* gates run after every attempt, and for slow test suites that dominates wall-clock time. Per-task gate overrides are a natural next step.

### 2. One git worktree per task, one integration branch per run

Each task gets a fresh worktree branched from the current integration tip. Passing work is committed there and merged into `relay/<run-id>/integration` with `--no-ff`, so every task is one reviewable merge.

*Alternatives:* one shared directory (parallel agents trample each other), or copying the repo (slow, and you lose git's merge machinery).

*Why it matters:* the user's branch and working tree are never touched. `.relay/` is added to `.git/info/exclude`, so runs don't pollute `git status`. A dirty tree is refused up front, because relay starts from `HEAD` and silently ignoring uncommitted work would be surprising.

### 3. Waves instead of a free-running DAG scheduler

Tasks are grouped into topological layers (Kahn's algorithm). Each layer runs in parallel up to `parallel`, and the next layer branches from the tip that contains everything before it.

*Alternative:* start each task the moment its own dependencies land. That is slightly faster, but a task's base commit then depends on timing, which makes runs harder to reason about and reproduce. Waves give a simple guarantee: a task always sees all work from earlier layers.

### 4. Retry ladder: cheap worker N times, then escalate

A failing attempt's gate output is fed back to the next attempt in the same worktree, so the agent fixes forward instead of starting over. After `max_attempts` the task moves to the escalation agent for `escalation_attempts` tries. Workers are told explicitly not to delete or weaken tests to pass.

This is where the cost model comes from. Most tasks should land on the cheap model, and only the hard tail pays frontier prices. The ledger shows whether that holds for a given codebase.

### 5. Merge conflicts: redo once on the new tip

Parallel tasks in the same wave can conflict. The planner is asked to avoid giving parallel tasks the same files, but that is advisory. On conflict, relay aborts the merge, discards that worktree, and redoes the task once from the updated integration tip.

*Alternative:* ask a model to resolve conflict markers. That is a second, harder task that is easy to get subtly wrong. Redoing a small task from a correct base is cheaper and safer.

### 6. Verification rounds produce sequential fix tasks

Verifier issues, and gate failures it didn't itemize, become next-round tasks chained by `depends_on`. Fixes usually touch the same code, so running them in parallel would mostly produce conflicts. `max_rounds` bounds the loop.

### 7. Agent-agnostic by a one-method interface

```go
type Agent interface {
    Name() string
    Run(ctx context.Context, req Request) (Result, error)
}
```

Two adapters cover almost everything:

- **CLI**: any headless agent (`claude -p`, `codex exec`, `opencode run`, `aider`). The prompt is substituted only where `{prompt}` is a whole argv element and is never interpolated into a string, so a prompt containing shell metacharacters can't execute anything. Prompts can also go on stdin.
- **Bedrock**: any Converse-capable model, with a minimal tool loop (`list_files`, `read_file`, `write_file`, and opt-in `run_command`). This is how a raw model like Ergo becomes a worker without a separate agent harness. File tools are confined to the worktree, absolute paths and `..` escapes are rejected, and `.git` is off limits. `run_command` is only offered when `allow_shell` is set.

The Bedrock client sits behind a one-method `Converser` interface, so the tool loop is fully tested without AWS.

### 8. Structured output with tolerant parsing and one retry

The planner and verifier must reply with JSON. Models wrap JSON in prose or code fences, so relay tries each `{` position (and any `json` fence) with a streaming decoder until one decodes. If that fails, or the plan fails validation (empty, duplicate ids, unknown dependencies, cycles, ids that aren't branch-safe), the agent gets one retry with the specific error appended.

### 9. Ledger and budget

Every call appends a JSONL entry with role, agent, task, attempt, duration, tokens, cost, and success. `budget_usd` is checked before each call, and a budget stop ends the run cleanly with a report. Only API adapters can meter cost, and CLI agents report $0. The summary says so rather than implying those runs were free.

### 10. Commits

Commits use the repository's configured git identity, so the developer is the author. A single `Agent:` line records which agent did the task, in which run and on which attempt. There is no shared bot identity and no co-author trailer.

### 11. Concurrency model

Plain goroutines, a semaphore per wave, and a mutex around integration merges. An actor framework (for example Ergo Framework, an Erlang/OTP-style library for Go) was considered for supervision and multi-node workers. It is not justified for a single-process CLI where the "supervisor" is just a retry loop. It would become worth it if workers move onto separate machines.

## Testing strategy

- **Unit tests** cover the pure logic: wave ordering, plan validation, JSON extraction, fix-task generation, config validation, gate early exit, ledger aggregation under concurrency, and path confinement.
- **Adapter tests**: the CLI adapter is tested with a prompt full of shell metacharacters to prove it is never interpreted. The Bedrock tool loop is tested against a scripted fake model that writes files, attempts a path escape, runs commands, and hits the turn limit.
- **Pipeline tests** run against **real git repositories** with fake agents. They cover retry on gate failure, dependency ordering (the dependent task asserts it can see its dependency's file), escalation, verifier-driven second rounds, a forced merge conflict and redo, skipped dependents, budget stops, planner JSON retry, and commit authorship.
- **Binary end-to-end test**: builds the real `relay` binary and drives it with shell-script agents through `run` and `plan`. It asserts the integration branch contents, a clean user checkout, no leftover worktrees, the report and ledger files, and refusal of a dirty tree. This test found a real bug: run IDs collided within the same second.
- Everything runs under `-race`. The concurrent suites were run 10 times in a row with no flakes.

## Known limitations and next steps

- Gates run the full command set per attempt. Next: per-task gate scoping.
- An interrupted run can't be resumed, though its branches remain for inspection. Next: resume from `report.json`.
- CLI agent cost is unmetered. Next: parse usage from `--output-format json` where agents support it.
- The `codex` and `opencode` command presets follow those tools' documented headless modes but have not been exercised in this repo's CI. `claude -p` flags were checked against the installed CLI.
- Text-only prompts. Ergo is text-only in its first release anyway.
