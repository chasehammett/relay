# 5. When things fail

Agents fail all the time. Services go down, rate limits hit, models time out, and sometimes a model says "done!" without changing anything. This page shows how relay handles each case, and the one rule it never breaks:

> **Absorb a failure where possible. Never turn a failure into a reported success.**

## Two layers: calls and attempts

Relay handles two different kinds of failure, at two different levels.

```
attempt 1 ─────────────────────────────────────────────── attempt 2 ...
  │                                                         (quality failure:
  ├─ call worker ✗ 503 ─ wait ─ call worker ✗ ─ wait ─┐      gates rejected the work,
  │                                                   │      so try again with the error)
  │   (infrastructure failure: retry the call,        │
  │    then use the fallback agent)                   │
  ├─ call fallback ✓ ◄────────────────────────────────┘
  ├─ gates ✗ ──────────────────────────────────────────────►
```

**Infrastructure failures** (crash, timeout, HTTP 429 or 5xx) happen at the **call** level, inside `call` in `internal/pipeline/resilience.go`:

1. **Retry** the same agent, but only if retrying can help: a 429 or a timeout can clear up, but a wrong API key fails the same way every time. Each wait is longer than the last: first `backoff_seconds`, then double, plus a random amount of extra wait (jitter) so parallel workers don't retry in lockstep. If the server says how long to wait (`Retry-After`), relay waits that long. No wait is longer than a minute.
2. **Fall back** to the agent's configured backup when retries run out, or at once for an error a retry cannot fix.
3. **Trip the circuit breaker** after several failures in a row: that agent is skipped for the rest of the run, so relay stops waiting on a dead service. Failing one hard task many times does not count. The agent has to fail on two different tasks, or the service itself has to fail (a timeout, a 5xx).

**Quality failures** (the agent answered, but the gates failed) happen at the **attempt** level, in `attempts` in `internal/pipeline/workers.go`. The gate output goes to the next attempt, so the agent fixes forward. After `max_attempts`, the task goes to the escalation agent.

That split explains a line in the eval demo that looks wrong at first:

```
| solver                   | tasks landed | first try | after retry | ...
| relay-chaos-worker-down  | 3            | 3 (100%)  | 0 (0%)      |
```

The worker was dead, yet every task landed on the first try. The fallback agent answered *inside* attempt 1, so no second attempt was needed. Compare the scenario where the worker answers but does nothing:

```
| relay-chaos-worker-noop  | 3            | 0 (0%)    | 3 (100%)    |
```

A worker that does nothing hasn't *failed* at the call level: it returned successfully. So relay catches it at the attempt level instead. An attempt that changes no files counts as a failed attempt. With `rotate_on_retry`, the retry goes to the next worker in the pool, which does the work.

## What happens when each role breaks

| broken | what relay does | if nothing can save it |
|---|---|---|
| planner, once | retries the call | the run ends with an error; nothing merged |
| worker, sometimes | retries the call | attempt ladder, then escalation |
| worker, completely | fallback agent; breaker stops calling the dead one | the task fails and tasks that depend on it are skipped; the run does not pass |
| worker does nothing | counts as a failed attempt; retry or escalation | the task fails; the run does not pass |
| verifier, completely | fallback agent | the run ends with an error; merged work stays on the branch for you to review |

The complete reference is [`docs/RESILIENCE.md`](../RESILIENCE.md).

## The pass rule, and why each part exists

A run passes only when the gates pass, the verifier approves, every planned task landed, and something changed. The first two were in the design from the start. The last two were added after relay got them wrong, as the first two bugs below show.

## Three real bugs, and what they teach

None of these were caught by the original tests. They surfaced once the tests became more demanding: hidden-test grading, chaos scenarios, and the race detector under load.

**1. The missing task.** A task failed every attempt. The code still built, because nothing had changed, and a lenient verifier approved the result, so relay reported success. *Lesson:* the verifier and the gates only see what was merged; they can't notice what is missing. *Fix:* every planned task must land, and unlanded tasks are requeued in the next round. *Test:* `TestVerifierPassDoesNotHideUnlandedTask` in `internal/pipeline/recovery_test.go`.

**2. The silent worker.** A worker that returned success without editing anything was recorded as "landed, no changes needed". *Lesson:* a silent failure is worse than a loud one, because nothing triggers a retry. *Fix:* a no-change attempt is a failed attempt, and an empty change can never pass. *Test:* `TestSilentNoopWorkerNeverPasses` in `internal/pipeline/resilience_test.go`.

**3. The colliding worktrees.** With several workers starting at once, some failed at random before doing anything. `git worktree add` takes lock files in the shared repository, and parallel calls collided. It only showed up under load, as a routing test that failed now and then. *Lesson:* run tests under the race detector *and* under load; intermittent failures are real bugs. *Fix:* one mutex around every git operation that changes repository metadata. Those take milliseconds, and agents still run in parallel. *Test:* `TestConcurrentWorktrees` in `internal/workspace/concurrency_test.go`.

## Check yourself

1. The Bedrock endpoint for your worker is down for the whole run, and there's no fallback configured. What happens to a task and to the tasks that depend on it?
2. Why does `worker-flaky` (every other call fails) show 100% first-try landings?
3. Why does relay add random extra time (jitter) to its backoff waits?

<details><summary>Answers</summary>

1. Each call is retried, then the breaker trips and the worker is skipped. The task's attempts fail, escalation runs if configured, and otherwise the task fails. Tasks that depend on it are skipped, and the run does not pass. Work that did land stays on the integration branch.
2. Each failed call is retried within the same attempt, and the retry succeeds. From the attempt's point of view, the first try worked.
3. Without it, parallel workers that failed at the same moment would all retry at the same moment, hitting the struggling service together again.

</details>

Next: [Measuring it](06-measuring.md).
