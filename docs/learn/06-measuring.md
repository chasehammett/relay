# 6. Measuring it

Anyone can build a pipeline of agents. The hard question is whether it works: does it resolve more real tasks, at a better cost, than one strong agent? Which of its features earn their keep? Relay answers with an evaluation harness, `relay mine` and `relay eval`, in `internal/eval`. This page walks through it using the real output of `make eval-demo`.

## The core idea: hidden tests

Take a real commit where a developer fixed something and added a test for it. Give an agent the code from *before* the commit and the commit's message as the task. Keep the commit's tests hidden. When the agent finishes, add the hidden tests and run them. If they pass, the agent solved the same problem the developer did.

This is how SWE-bench, the best-known coding-agent benchmark, works. Relay uses the same method on fresh commits, because public benchmarks built from popular repositories leak into model training data. A model that has memorised the answer scores well without being good. [`docs/EVALUATION.md`](../EVALUATION.md) has the details and sources.

## Step 1: mining tasks (`relay mine`)

The eval demo builds a small Go repository with four commits: a starting point, then three that each add or fix a function *with a test*. Mining turns each of those three into a task:

```
candidate 63cd6a2d06d7: 1 code file(s), 1 test file(s)
  task calc-63cd6a2d06d7: 1 FAIL_TO_PASS, 2 PASS_TO_PASS
```

For each commit, `Mine` in `internal/eval/mine.go` runs these named steps:

1. **`split`**: separate the commit into the fix (code files) and the hidden tests (`*_test.go` files).
2. **`measure`**: run the tests three ways. *Base* is the old code with the old tests. *Pre* is the old code with the new tests, which should fail. *Post* is the commit itself, which should pass. Pre and post run twice each.
3. **`Classify`** (`classify.go`) sorts every test. Tests that fail before the fix and pass after it are **FAIL_TO_PASS**: they prove the fix. Tests that pass both times are **PASS_TO_PASS**: they prove nothing else broke. Tests that pass sometimes and fail other times are **flaky** and dropped.
4. **`validate`**: grade the human's own fix (it must pass) and an empty change (it must fail). A task that fails either check is rejected, with the reason written to a file.

So "1 FAIL_TO_PASS, 2 PASS_TO_PASS" means: one new test that the fix must make pass, and two existing tests that must keep passing.

## Step 2: grading (`Grade` in `grade.go`)

For every task and every solver:

1. The solver gets a copy of the repository at the old commit, made by `NewSolverCheckout` (`checkout.go`). **This copy contains no history after that commit.** A normal clone would let an agent run `git log --all` and read the answer; relay's tests include a solver that tries exactly that.
2. The solver works. Relay saves its changes as a patch.
3. In a fresh copy, relay applies the patch, then the hidden tests, then runs them. Any edits the solver made to the hidden test files are discarded, so a solver can't rewrite its own exam.
4. **Resolved** means every FAIL_TO_PASS test passes and every PASS_TO_PASS test still passes.

## Step 3: reading the report

### Harness checks

```
- oracle-gold: 3/3 resolved (must be 100%) PASS
- oracle-delete-tests: 0/3 resolved (must be 0%) PASS
- oracle-empty: 0/3 resolved (must be 0%) PASS
```

Before trusting any agent's score, check the ruler. The **oracles** are fake solvers whose correct scores are known in advance:
- **gold** applies the developer's real fix, so it must resolve everything;
- **empty** does nothing, so it must resolve nothing;
- **delete-tests** deletes the tests, so it must resolve nothing.

If any of these is wrong, the harness is broken and no other number means anything.

### Solvers

```
| solver | resolved | rate   | 95% CI       | ...
| relay  | 3/3      | 100.0% | 43.9–100.0%  |
```

The **95% CI** (confidence interval) is the honest part. Three out of three looks perfect, but with only three tasks, the true rate could plausibly be anywhere from 44% to 100%. More tasks narrow the range. Relay uses the **Wilson** interval (`Wilson` in `stats.go`), which stays sensible at small sample sizes; agent evaluations are usually small.

### Orchestration

```
| solver | attempts | true accept | false accept | false reject | true reject | verdict precision |
| relay  | 3        | 3           | 0            | 0            | 0           | 100%              |
```

This compares relay's own opinion (did it report "passed"?) with the hidden tests. A **false accept** is relay saying "passed" when the tests say the work is wrong. It is the most important number to keep at zero, because it means relay misled you.

The same section shows how tasks landed (first try, after a retry, via escalation) and which worker landed them.

### Resilience

Each chaos scenario breaks one agent and compares the result with the unbroken run:

```
| scenario    | resolved | unbroken baseline | retries | fallbacks | ... | false accepts |
| worker-down | 3/3      | 3/3               | 3       | 3         | ... | 0             |

Invariant PASS: no injected fault produced a reported success that the hidden tests reject.
```

### Paired comparisons

```
| A     | B                        | pairs | only A | only B | both | neither | p |
| relay | relay-chaos-worker-down  | 3     | 0      | 0      | 3    | 0       | 1 |
```

This asks whether two solvers really differ. Only tasks where *exactly one* of them succeeded count as evidence. Here there are none ("only A" and "only B" are both 0), so p = 1: no evidence of a difference. The test is the **exact McNemar** test (`McNemarExact` in `stats.go`). As a rule of thumb, p below 0.05 means a difference is unlikely to be chance.

## Ablations: which features earn their keep

`relay eval -ablate relay.json` runs relay alongside versions of itself with one feature switched off: no retries, no verify loop, no escalation, no worker pool, no routing. It also runs single agents on their own. Paired comparisons then show what each feature contributes, measured on hidden tests rather than assumed. The tests in `internal/eval/orchestration_test.go` and `routing_test.go` build situations where a feature is essential, and check that switching it off loses exactly those tasks.

## What the demo does and doesn't prove

The demo uses scripted agents. It proves the *machinery* is correct: mining, grading, oracles, chaos handling and statistics all behave as designed. It says nothing about how good any AI model is. For that, point `relay mine` at a repository of yours, using commits from after your models' training cutoff, and run `relay eval` with real agents.

## Check yourself

1. Why must the gold oracle score 100% before you trust anything else?
2. A solver resolves 9 of 10 tasks. Is it better than one that resolves 8 of 10?
3. Why doesn't the solver's copy of the repository include later commits?

<details><summary>Answers</summary>

1. Gold is the developer's real fix. If it doesn't pass, the tasks or the grader are broken, so every other score is measured with a broken ruler.
2. You can't tell from those numbers alone. Look at the paired comparison: on how many tasks did only one of them succeed? With one or two such tasks, p will be far above 0.05. Run more tasks.
3. Later commits contain the answer. An agent could read the fix out of git history instead of solving the problem.

</details>

Next: [The Go in relay](07-go-in-relay.md).
