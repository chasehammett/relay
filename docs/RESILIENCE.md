# Resilience: what happens when an agent fails

Agents fail. Endpoints return 503s, CLIs crash, models time out, rate limits hit. Worst of all, an agent sometimes reports success without having done anything. relay's rule:

> **Absorb a failure where possible. Never turn a failure into a reported success.**

## The mechanisms

Every agent call, for every role, goes through `pipeline.call` (`internal/pipeline/resilience.go`):

1. **Retry with exponential backoff and jitter.** The first retry waits `backoff_seconds`, and each later one doubles it. Up to 50% random jitter is added so parallel workers don't retry in lockstep. `call_retries` (default 2) sets the number of retries. Cancellation and budget errors are never retried.
2. **Fallback.** When an agent's retries run out, the call moves to its configured fallback (`"fallbacks": {"ergo": "claude"}`). Chains are followed and cycles are rejected at config load. The commit, ledger and trace all credit the agent that actually did the work.
3. **Circuit breaker.** After `breaker_threshold` consecutive failures (default 3), the agent is taken out of the rest of the run and later calls go straight to its fallback. A dead endpoint stops costing retry time. The breaker is per run.

Two pipeline rules close the gaps the mechanisms above cannot:

4. **An attempt that changes nothing is a failed attempt.** It is retried and escalated like any other failure.
5. **A run passes only if every planned task landed and the change is not empty.** The verifier and the gates only see what merged, so they cannot notice what is missing.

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

Faults are injected by `bench.Faulty`, which wraps a real agent and keeps its name. The configured fallbacks therefore still apply, exactly as they would in production.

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
