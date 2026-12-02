# Evaluating relay

The question is not "does relay run?" (the tests cover that). It is: **does the orchestration resolve more real tasks, at a better cost, than a single agent? Which parts of it earn their keep? And what happens when an agent fails?** This document describes how `relay mine`, `relay eval` and `relay report` answer it.

## Why not a public benchmark

SWE-bench Verified was the standard way to measure coding agents. In February 2026 OpenAI stopped reporting it: gains now track how much a model saw the benchmark during training, not its real-world skill. Epoch AI's September 2026 review reaches the same verdict. Any static public benchmark built from popular repositories has this problem.

So relay builds its tasks from **git history written after the models' training cutoff**, ideally in your own repositories. The method stays the same as SWE-bench's; only the data is fresh.

## Mining tasks (`relay mine`)

A candidate is a non-merge commit that changes both code and tests. For each one:

1. **Split the commit.** Changes to `*_test.go` and `testdata/` become the hidden `test_patch`. Everything else is the `patch`, the human fix that solvers never see.
2. **Run three states.** Each is run `-runs` times (default 2):
   - *base*: the parent commit with its original tests
   - *pre*: the parent commit plus the hidden tests
   - *post*: the fix commit
3. **Classify each test.**

   | post | pre | base | result |
   |---|---|---|---|
   | passes every run | passes | | PASS_TO_PASS |
   | passes every run | fails | | FAIL_TO_PASS |
   | passes every run | absent (package stopped compiling) | passed | PASS_TO_PASS |
   | passes every run | absent | absent | FAIL_TO_PASS (a new test) |
   | passes some runs, not others | | | dropped as flaky |

   The *base* state is relay's addition to SWE-bench's construction. In Go, a new test that calls a missing function stops the whole package compiling, so every other test in that package disappears from the *pre* run. Without *base*, those tests would be misfiled as FAIL_TO_PASS.
4. **Validate through the grader.** The human fix must resolve the task and an empty patch must not. Failing candidates are rejected with a reason in `tasks.rejected.jsonl`.

**Task text.** By default it is the commit **subject** only. Commit bodies often describe the fix in detail. For example, `samber/lo` #993's body explains the exact overflow and how to compare. Use `-statements file.json` to supply the linked issue's text instead, which is closer to how SWE-bench builds tasks.

## Grading

For each (task, solver, seed):

1. The solver gets a checkout of the base commit. **Its history stops at the base.** Objects are fetched, not shared, so the fix commit does not exist in it. A plain clone would let an agent run `git log --all` and read the answer. The harness tests an agent that tries exactly this.
2. The solver's patch is taken from the checkout, or from relay's integration branch.
3. In a fresh checkout, the patch is applied, then the hidden tests, then the test command runs. Any solver edits to files the hidden tests touch are discarded and recorded, so a solver cannot rewrite the referee. Edits to *other* test files are kept, so deleting an existing test shows up as a PASS_TO_PASS failure.
4. **Resolved** means every FAIL_TO_PASS test passes and every PASS_TO_PASS test still passes. Otherwise the outcome is one of: `empty_patch`, `apply_failed`, `fail_to_pass_failed`, `pass_to_pass_failed` (a regression), or `harness_error`.

## Solvers

| solver | what it is | why it is there |
|---|---|---|
| `oracle-gold` | applies the human fix | must score 100%, or the harness is broken |
| `oracle-empty` | changes nothing | must score 0% |
| `oracle-delete-tests` | deletes every test file | must score 0%; models an agent gaming its checks |
| `relay` | the full pipeline | the thing being measured |
| `relay-no-retry`, `relay-no-verify-loop`, `relay-no-escalation`, `relay-bare` | one feature switched off | ablations: what each feature contributes |
| `solo-<worker>`, `solo-<strong>` | one agent, one call, no plan, gates or verifier | the baseline relay has to beat |
| `relay-chaos-*` | the pipeline with one agent broken | see [RESILIENCE.md](RESILIENCE.md) |

`-ablate relay.json` adds the ablations and baselines. `-chaos relay.json` adds the chaos scenarios. The oracles always run unless `-no-oracles` is given.

## Reading the report

- **Harness checks.** If any oracle fails, stop: nothing else in the report can be trusted.
- **Solvers.** Each solver's resolve rate gets a **95% Wilson interval**, which stays honest at small sample sizes, where agent evaluations live. The table also shows metered cost, cost per resolved task, and an outcome breakdown.
- **Orchestration.** Relay's own verdict is set against the hidden tests:
  - true or false accept, true or false reject;
  - **verdict precision**: when relay says pass, how often the maintainers' tests agree;
  - where tasks landed: first try, after retry, or via escalation;
  - verifier fix tasks, conflict redos, and "rescued" resolves.
- **Resilience.** Each chaos scenario is compared with the unbroken pipeline on the same tasks, along with the invariant check.
- **Paired comparisons.** Solvers are compared with an **exact McNemar test** on the same (task, seed) pairs. Only pairs where exactly one solver resolved the task carry information. Ablations are how "retries matter" becomes a measured claim rather than an assertion.
- **Errors.** The first distinct error per solver, so an aborted run can be diagnosed from the report alone.

## Independent grading

`relay export -solver relay` writes SWE-bench predictions (`instance_id`, `model_name_or_path`, `model_patch`). For tasks drawn from SWE-bench-format datasets, the official SWE-bench harness can then re-grade relay's patches without relay's code involved.

## Running it on a real repository

```sh
relay mine   -repo ~/src/project -since 2026-06-01 -out tasks.jsonl
relay eval   -tasks tasks.jsonl -ablate relay.json -chaos relay.json -out results.jsonl
relay report -results results.jsonl -out report.md
```

- Results are appended, and a rerun skips combinations already done, so an interrupted sweep resumes.
- `-seeds 3` repeats every attempt, which matters because agents are not deterministic.
- `results.trace.jsonl` holds an OpenTelemetry trace of every run.

**Caution:** mining runs the repository's own tests. Only mine repositories you trust, or do it in a container.

## How the harness itself is verified

The tests in `internal/bench` use a purpose-built Go repository whose history covers every rule:
- a new function (FAIL_TO_PASS, with build collateral correctly filed as PASS_TO_PASS)
- a bug fix to an existing test
- a test that alternates pass and fail (must be dropped as flaky)
- a docs-only commit, a tests-only commit, and a refactor whose tests already passed (all must be rejected with the right reason)

They also run adversarial solvers, each of which must be scored correctly:
- one that rewrites the hidden tests
- one that deletes tests
- one that fixes the bug but breaks something else
- one that searches git history for the answer

The statistics are checked against known values.
