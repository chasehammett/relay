# Resilience: what happens when an agent fails

Agents fail. Endpoints return 503s, CLIs crash, models time out, rate limits hit. Worst of all, an agent sometimes reports success without having done anything. relay's rule:

> **Absorb a failure where possible. Never turn a failure into a reported success.**

## The mechanisms

Every agent call, for every role, goes through `pipeline.call` (`internal/pipeline/resilience.go`). Factory agent stations follow the same `call_retries`, backoff and `fallbacks` (`runWithFallback` in `internal/factory/stages.go`). Inside one call, relay's harness also retries a transient error on any turn after the first, in place, so the conversation is kept (`docs/HARNESS.md`).

1. **Retry, if retrying can help.** Errors are classified first (`internal/agent/errors.go`).
    - Retried: 408, 429 and 5xx responses, Bedrock throttling and server errors, timeouts, crashes and unreachable endpoints.
    - Never retried, going straight to the fallback: other 4xx (a bad key), Bedrock validation and access errors, a CLI that exited non-zero (the attempt ladder retries that with the error as feedback), cancellation and the budget.
    - The first retry waits `backoff_seconds` and each later one doubles it, with up to 50% jitter so parallel workers don't retry in lockstep. A server's `Retry-After` is honoured, and no wait exceeds `max_backoff_seconds` (default 60). `call_retries` (default 2) sets the number of retries.
    - Bedrock's own SDK retries are off, so retries do not stack.
2. **Fallback.** When an agent's retries run out, the call moves to its configured fallback (`"fallbacks": {"ergo": "claude"}`). Chains are followed and cycles are rejected at config load. The commit, ledger and trace all credit the agent that actually did the work.
3. **Circuit breaker.** After `breaker_threshold` consecutive failures (default 3), the agent is taken out of the rest of the run and later calls go straight to its fallback. A dead endpoint stops costing retry time. The breaker is per run. Transport failures (timeouts, 5xx, connection errors, crashes) always count. A rate limit (429) never counts: the endpoint is alive and the retry already waits as asked, so a busy provider is not taken out of the run. A plain failure counts only once the streak spans two different tasks, so one task an agent cannot do never takes it out of the run for the others.

Every call also has limits:
- **Time.** `timeout_minutes` (default 30) applies to every agent type. CLI agents are limited on their whole process group, API agents through `agent.Timed`. A timeout is a transport failure.
- **Budget.** `budget_usd` is checked before each call and after every model turn inside it, counting the running cost of every call in flight. The worst overshoot is one model turn per call in flight.

Two pipeline rules close the gaps the mechanisms above cannot:

4. **An attempt that changes nothing is a failed attempt.** It is retried and escalated like any other failure.
5. **A run passes only if every planned task landed and the change is not empty.** The verifier and the gates only see what merged, so they cannot notice what is missing.
6. **A task's change must survive its wave.** If a later merge in the same wave (usually a conflict redo) replaced the lines a task added, that task is marked `overwritten`, counts as not landed, and is redone. The redo of a conflict is told what conflicted and that the other change must be kept.
7. **Git decides what landed.** Each merge commit carries a `Relay-Task` trailer. After a crash, `relay resume` records any task merged after the last checkpoint instead of running it again. Checkpoints are written after every task.

## What each failure looks like

| failure | absorbed by | if nothing can absorb it |
|---|---|---|
| planner errors once | retry | the run ends with an error and a report; nothing merged |
| worker flaky | retry | attempt ladder, then escalation |
| worker down | fallback, then breaker | task fails; dependents are skipped; the run does not pass |
| worker silently does nothing | treated as a failed attempt; retried on another pool member, then escalation | task fails; the run does not pass |
| verifier down | fallback | the run ends with an error; merged work stays on the integration branch for review |
| budget exhausted | not retried, by design | the run stops cleanly with a report |

## Chaos scenarios

`relay eval -chaos relay.json` runs the full pipeline once unbroken and once per scenario, on the same tasks, graded by the same hidden tests:

| scenario | fault |
|---|---|
| `planner-blip` | the planner's first call fails |
| `worker-flaky` | every other worker call fails |
| `worker-down` | every worker call fails |
| `worker-noop` | the worker "succeeds" but changes nothing |
| `verifier-down` | every verifier call fails |

Faults are injected by `eval.Faulty`, which wraps a real agent and keeps its name. The configured fallbacks therefore still apply, exactly as they would in production.

For each scenario the report shows:
- resolved tasks, against the unbroken baseline;
- retries, fallbacks and breaker trips;
- aborted runs and false accepts.

It ends with the invariant check:

```
Invariant PASS: no injected fault produced a reported success that the hidden tests reject.
```

An **aborted** run is acceptable: it stopped and said so. A **false accept** is not: relay claimed success on broken work. The goal is zero false accepts under every scenario, while resolving as many tasks as the unbroken pipeline.

## Seeing it in a trace

Retries are separate `invoke_agent` spans carrying `relay.call.try`. Fallback calls carry `relay.fallback_for`. The root `invoke_workflow relay` span records totals in `relay.call_retries`, `relay.fallbacks` and `relay.breaker_trips`. Any OTLP backend (Jaeger, Grafana Tempo, Honeycomb, Datadog) shows the recovery path without custom parsing.

## Try it

```sh
./examples/eval-demo/demo.sh
```

This runs every scenario against three mined tasks using scripted agents. Each failure is recovered by the mechanism meant for it:
- `planner-blip` and `worker-flaky` by retries
- `worker-down` and `verifier-down` by fallbacks
- `worker-noop` by `rotate_on_retry`, which hands the retry to another worker in the pool; without a pool, escalation rescues it

The report's "landed by worker" table shows the recovery: under `worker-down`, every task lands on the backup worker.
