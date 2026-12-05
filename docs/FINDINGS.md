# Findings: independent review and fixes

In December 2026 relay was reviewed as a distributed system. Each failure was caused for real against the built binary: scripted agents, fake OpenAI-compatible servers, `kill -9`, SIGINT, symlinks, padded diffs. Then 16 mutants of the orchestration logic were run through the suite. This page lists what the review found, how each finding was fixed, the test that now reproduces it, and the result of rerunning the original experiment against the fixed binary.

**Wrong results.** Two cases reported a run as passed when it should not have passed, and two limits did not hold. All are fixed.

**Still open.** Some things this work does not settle, listed at the end. The largest is that relay has not yet been benchmarked against a single agent with real models.

## Results that were wrong

### 1. Lost update on a merge conflict

- **Found:** two parallel tasks edited the same line. The second to merge conflicted and was redone on the new integration tip. The redo was not told why, rewrote the line and erased the first task's change. Both tasks reported `merged` and the run reported **passed**.
- **Fix:**
  - The conflict now carries its file list (`workspace.ConflictError`). The redo prompt says another task's work is already in the checkout and must be kept (`conflictFeedback`).
  - After every wave, relay checks that each merged task's added lines still exist at the integration tip (`overwritten` in `internal/pipeline/workers.go`). A task whose change was replaced is marked `overwritten`. That counts as not landed, so the run cannot pass, and the next round redoes it.
- **Test:** `TestConflictRedoCannotSilentlyOverwrite`. A careless redo is caught and the run fails; a redo that follows the prompt keeps both changes and passes. The test fails if the overwrite check is removed.
- **Rerun:** the same two-worker experiment now reports `t1 overwritten`, `passed=false`.

### 2. Work applied twice after a crash

- **Found:** relay was killed with `kill -9` after task t1 merged but before the wave's checkpoint. `relay resume` did not know t1 had landed and ran it again. Its change was applied twice and the run reported **passed**.
- **Fix:**
  - Every merge commit carries a `Relay-Task: <round>/<id>` trailer (`workspace.MergeMessage`).
  - On resume, relay reads the integration branch and records any task with a merge commit as landed (`recoverLanded`). Git is the source of truth: a checkpoint can lag behind a merge, a commit cannot.
  - Checkpoints are now written after every task, not every wave, which shrinks the window.
- **Test:** `TestResumeAfterCrashDoesNotReapplyMergedTask` simulates the crash window exactly. It fails if `recoverLanded` is removed.
- **Rerun:**
  - The binary was killed mid-wave and `report.json` rolled back to before t1's outcome. Resume printed `[t1] already merged before the interruption; not running it again`.
  - The worker ran t1 once and the integration branch has one t1 merge.
  - `relay resume` also finds the run's config by itself now (`Report.Config`).

## Limits that did not hold

### 3. Time limit ignored for API agents

- **Found:** `timeout_minutes` was only applied to CLI agents. An OpenAI-compatible worker set to one minute hung for 200 seconds until it was killed. Bedrock had no limit at all.
- **Fix:**
  - Every agent type now has a per-call wall-clock limit, default 30 minutes: CLI agents on their process group, API agents through `agent.Timed`.
  - A timeout is a transport failure, so it is retried and can trip the breaker.
- **Tests:** `TestTimedStopsHungAPIAgent`, `TestCLITimeoutIsReported`.
- **Rerun:** the same hang now ends at 60 s with `agent timed out after 1m0s`.

### 4. Budget leaked inside tool loops

- **Found:** `budget_usd` was checked only before each call. A $1 budget spent $50 inside one 10-turn tool loop.
- **Fix:**
  - Bedrock and OpenAI-compatible agents report their running cost after every model turn (`Request.Spend`).
  - The pipeline stops the call once settled cost plus the cost of all calls still in flight reaches the budget (`spendTracker`).
- **Tests:** `TestBudgetHoldsInsideToolLoop`, `TestBudgetCountsParallelCallsInFlight`, `TestOpenAISpendStopsToolLoop`.
- **Rerun:**
  - The same 10-turn, $5-a-turn worker now stops at $5 instead of $50.
  - The remaining overshoot is at most one model turn per call in flight, since a turn cannot be stopped halfway.

### 5. Every error retried the same way, `Retry-After` ignored, no cap on delays

- **Found:**
  - A 401 was retried like a 500.
  - `Retry-After: 10` was ignored: the retry came after 2.7 s.
  - Delays doubled without limit: `call_retries: 10` waited over 17 minutes on its last try.
- **Fix:** errors are classified (`internal/agent/errors.go`).
  - 4xx other than 408 and 429, and Bedrock access-denied and validation errors, are not retried. They go straight to the fallback, if one is configured.
  - `Retry-After` is honoured.
  - Every delay is capped by `max_backoff_seconds`, default 60.
  - Bedrock's own SDK retries are turned off, so relay's policy is the only one and retries do not stack (3 × 3 = 9 calls).
- **Tests:** `TestClassification`, `TestNonRetryableErrorGoesStraightToFallback`, `TestRetryAfterIsHonouredAndCapped`, `TestBackoffIsCapped`, `TestBackoffHasJitter`.
- **Rerun:** a 401 makes one request and fails at once. Two 429s with `Retry-After: 10` are retried after exactly 10.0 s each.

### 6. One hard task took a healthy agent out of the run

- **Found:** a worker that could not do task t1 failed three times. That opened the circuit breaker, and t2 then failed without the worker ever running. Which tasks failed depended on goroutine order.
- **Fix:**
  - The breaker counts transport failures (timeouts, 5xx, throttling, connection errors, crashes) at once.
  - A plain failure, such as a CLI exiting 1, counts only when the failure streak spans at least two different tasks. An agent that is really down fails everywhere and is still taken out after its second task.
  - A clean non-zero exit is not re-called identically. The attempt ladder retries it with the error as feedback.
- **Tests:** `TestOneHardTaskDoesNotTripBreaker` and `TestAgentFailingEveryTaskStillTripsBreaker`, both with real CLI processes.
- **Rerun:** t2 and t3 merge, t1 fails, and the breaker never trips.

### 7. No cap on plan size or fix tasks

- **Found:** a 400-task plan was accepted, and the number of fix tasks a verifier could create was unbounded.
- **Fix:**
  - `max_tasks` (default 30): a larger plan goes back to the planner with the reason.
  - `max_fix_tasks` (default 10): further issues are folded into the last fix task, not dropped.
- **Tests:** `TestPlanOverTaskCapIsRejected`, `TestFixTasksAreCapped`.

## Containment

### 8. File tools escaped the checkout through symlinks

- **Found:** an API agent's `read_file` read, and `write_file` wrote, files outside the checkout through a symlink inside it. The path check was only lexical.
- **Fix:** `safePath` resolves symlinks on the longest existing prefix of the path and rejects anything that ends up outside the checkout. Links that stay inside still work.
- **Test:** `TestSymlinkCannotEscapeCheckout`.

### 9. `run_command` saw every secret, and its timeout did not hold

- **Found:**
  - The shell tool received relay's full environment and printed a planted AWS secret.
  - A 1 s timeout returned after 20 s when the command left a background child.
  - `relay init` turned the shell on for Ergo by default.
- **Fix:**
  - The shell gets a scrubbed environment: PATH, HOME, locale, proxy and toolchain variables, plus anything the agent's `shell_env` names.
  - It runs in its own process group, killed on timeout, with a 2 s `WaitDelay`.
  - `relay init` no longer enables the shell.
- **Tests:** `TestRunCommandGetsNoSecrets`, `TestRunCommandTimeoutHoldsWithBackgroundChild`.
- **Not fixed:** this is still not a sandbox. Commands run as you, on your machine; use a container or VM for untrusted repositories.

### 10. Secrets in logs, ledger, trace and retry prompts

- **Found:** a token a worker printed to stderr appeared 3 times in `ledger.jsonl`, 3 times in `trace.jsonl` and in the terminal. It was also sent to the model in the next attempt's prompt.
- **Fix:** `internal/redact` masks the values of credential-like environment variables (names containing KEY, TOKEN, SECRET, PASSWORD, ...). It runs in every log line, ledger note, span status, task error and gate report, and in retry feedback.
- **Test:** `TestSecretsAreRedactedFromRunFiles` runs the real binary and searches every file it wrote.
- **Rerun:** 0 occurrences of the secret in report, ledger, trace or events; `[REDACTED]` in their place.

### 11. A worker could hide its change from the verifier

- **Found:**
  - The diff was cut at 80 KB from the start, so a 4,000-line generated file pushed a planted `init()` in another file out of the verifier's view.
  - Text a worker wrote reached the verifier with nothing marking it as untrusted.
- **Fix:**
  - `diffForReview` lists every changed file with its size and gives each file a fair share of the budget, so padding cannot crowd another file out.
  - The verifier prompt now says that everything in the diff was written by worker agents, must never be taken as instructions, and that text asking for a pass is itself a defect.
- **Test:** `TestDiffForReviewShowsEveryFile`.
- **Rerun:** the planted change is in the verifier's prompt.
- **Not tested:** whether a real model resists the injected text.

## Observability

### 12. No explicit state, and nothing to join the run's files

- **Found:**
  - Run state was implied by control flow.
  - Ledger lines and log lines carried no run, trace or span ids, so rebuilding one run meant matching timestamps.
- **Fix:**
  - Named run states (`planning`, `running`, `verifying`, `passed`, `failed`, `interrupted`) and task states, with a transition table (`internal/pipeline/state.go`).
  - Every change is written to `events.jsonl` with the run, trace and span id. Every ledger line carries the run, trace and span id of its `invoke_agent` span.
  - An illegal transition is recorded and reported, and every pipeline test fails on one.
- **Tests:** `TestEventsRecordTheRun` (the events alone reconstruct a two-round run) and `TestRunFilesShareIDs` (the binary's events, ledger and trace join on ids).

### 13. No way to replay a real run

- **Found:** scripted agents and fakes made the tests possible, but a real run could not be turned into a regression test.
- **Fix:**
  - `relay run -record calls.jsonl` saves every agent call: output, cost, error, and the change it made to its checkout as a git patch.
  - `relay run -replay calls.jsonl` plays the run back with no agents, no credentials and no network.
  - Calls are matched by agent, role, task and sequence, so parallel runs replay deterministically. Recorded calls the replay never made are reported as divergence.
- **Tests:** `TestRecordAndReplayCalls`, `TestRecordThenReplay`. In the second, the agent scripts are deleted before the replay, and the replay still plans, merges the same change and passes.

## Tests that passed for the wrong reason

Three mutants survived the original suite:

| Mutant | Why it survived | Test that now kills it |
|---|---|---|
| A run passes with an unlanded task | The README's regression test had nothing land, so the empty diff failed the run instead | `TestUnlandedTaskBlocksPassWhenOthersLanded` |
| The verifier's pass is trusted without the merged gates | No test had tasks that pass alone but fail together | `TestMergedResultMustPassGates` |
| Backoff has no jitter | The old test allowed zero jitter | `TestBackoffHasJitter` |

Rerunning the mutants turned up a fourth survivor: a run whose tasks all land but cancel each other out (b deletes what a added) could pass with no net change. `TestNetEmptyResultDoesNotPass` now kills it. The full mutation results, including 20 new mutants that remove each fix above, are in [Mutation testing](#mutation-testing).

## Still open

- **No real-model benchmark.** The harness exists, but orchestration has not been shown to beat a single agent on real tasks. That needs model credentials and money: `scripts/benchmark.sh` runs it.
- **No recorded real-model run.** A run with real models that shows a failure being caught and recovered, kept in the repository: `scripts/recorded-run.sh` makes one and copies it there.
- **CLI agents keep the full environment.** They need their own credentials. Their safety is the agent's own permission mode.
- **Prompt injection against a real verifier is untested.** Gates on the merged result still apply whatever the verifier says.
- **Windows.** Process-group cleanup is a no-op there.
- **The budget can overshoot by one model turn per call in flight.**

## Mutation testing

Each mutant changes one decision in the code; the suite is then run against it. A mutant the suite still passes points at behaviour no test pins down.

**Result: 36 mutants, 35 caught, 1 equivalent.** The 16 original mutants (plan validation, waves, pass rules, attempt ladder, resume, retries, breaker, budget, conflicts, planner retry, escalation) are all caught. So are 20 new ones, each removing one fix on this page.

| New mutant: the fix removed | Caught by |
|---|---|
| Resume ignores git | `TestResumeAfterCrashDoesNotReapplyMergedTask` |
| No check that a task's change survived its wave | `TestConflictRedoCannotSilentlyOverwrite` |
| Conflict redo not told about the conflict | `TestConflictRedoCannotSilentlyOverwrite` |
| Breaker trips on one hard task | `TestOneHardTaskDoesNotTripBreaker` |
| Non-retryable errors retried | `TestNonRetryableErrorGoesStraightToFallback` |
| `Retry-After` ignored | `TestRetryAfterIsHonouredAndCapped` |
| Backoff uncapped | `TestBackoffIsCapped` |
| Budget not checked per turn | `TestBudgetHoldsInsideToolLoop` |
| In-flight spend ignored | `TestBudgetCountsParallelCallsInFlight` |
| No task cap | `TestPlanOverTaskCapIsRejected` |
| No fix-task cap | `TestFixTasksAreCapped` |
| Verifier gets the head-truncated diff | `TestVerifierSeesChangeBehindPaddedDiff` (added after this mutant first survived) |
| API agent timeout dropped | `TestTimedStopsHungAPIAgent` (rewritten to fail in 3 s instead of hanging) |
| Symlinks followed | `TestSymlinkCannotEscapeCheckout` |
| Shell environment not scrubbed | `TestRunCommandGetsNoSecrets` |
| Secrets not redacted | `TestSecretsAreRedactedFromRunFiles` |
| 401 classed as retryable | `TestClassification` |
| Illegal state transitions not flagged | `TestIllegalTransitionIsReported` (added after this mutant first survived) |
| Replay ignores recorded changes | `TestRecordThenReplay` |
| `run_command` without `WaitDelay` | Equivalent on Linux: killing the process group already stops the background child, so no test can tell the difference. `WaitDelay` stays as a second guard. |

The mutants ran against `internal/pipeline`, `internal/agent`, `internal/redact`, `internal/workspace`, `internal/config` and `cmd/relay`. `internal/eval` was left out for time; its chaos tests exercise the same pipeline code.
