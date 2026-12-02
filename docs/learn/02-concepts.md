# 2. Concepts

Every term relay uses, in the order you meet them during a run. Each entry says what the term means and where it lives in the code.

## The setup

**Agent.** Anything that takes a prompt and does work in a folder. In code, an agent is any type with two methods, `Name()` and `Run(ctx, Request)`. That is the `Agent` interface in `internal/agent/agent.go`. There are three kinds:

| type | what it is | file |
|---|---|---|
| `cli` | a command-line agent such as `claude -p` or `codex exec` | `internal/agent/cli.go` |
| `bedrock` | a model on Amazon Bedrock (Ergo, Claude, Nova, Kimi) | `internal/agent/bedrock.go` |
| `openai` | any OpenAI-compatible API (OpenAI, Groq, Ollama, vLLM) | `internal/agent/openai.go` |

**Role.** The job an agent does in a run: **planner**, **worker**, **escalation** (a stronger worker used when the normal worker gives up), or **verifier**. One agent can fill several roles.

**Config.** The `relay.json` file. It names your agents, assigns roles, and lists your gates. Loaded and checked by `internal/config`.

**Gate.** A shell command that must exit 0 for work to count, usually your build and tests, such as `go test ./...`. Run by `gates.Run` in `internal/gates/gates.go`.

## The run

**Goal.** What you ask for, in plain English: `relay run "add a --version flag"`.

**Plan and task.** The planner turns the goal into a plan: a list of small **tasks**. Each task has an id, instructions, a way to tell it is done, optional **dependencies** on other tasks, and an optional **difficulty** (easy, medium or hard). Types are in `internal/pipeline/plan.go`.

**Wave.** A group of tasks whose dependencies are all finished, so they can run at the same time. If task B depends on A, A runs in wave 1 and B in wave 2. Computed by `Waves` in `internal/pipeline/waves.go`.

**Worktree.** A second working copy of the same git repository, in its own folder. Every task gets its own worktree, so parallel workers never edit the same files. Managed by `internal/workspace/repo.go`.

**Integration branch.** The branch where finished tasks are merged: `relay/<run-id>/integration`. It is the run's result. Your own branch is never touched.

**Attempt.** One try by one worker at one task: run the agent, run the gates, then commit and merge if they pass. If the gates fail, the error output goes to the next attempt. `max_attempts` sets how many attempts the worker gets.

**Escalation.** After the worker uses up its attempts, the task goes to the escalation agent, usually a stronger model.

**Landed.** A task that passed its gates and merged into the integration branch.

**Round.** One full pass of running tasks and then verifying. If the verifier finds problems, they become **fix tasks** for the next round. `max_rounds` sets the limit.

**Passed.** Relay's final verdict. A run passes only when all four of these hold:
1. the gates pass on the merged result;
2. the verifier approves;
3. every planned task landed;
4. something actually changed.

See `Run` in `internal/pipeline/pipeline.go`.

## Choosing workers

**Pool.** Several worker agents sharing the tasks, assigned round robin in plan order.

**Rotate on retry.** Each retry of a task goes to the next agent in the pool, so a different model gets a turn.

**Difficulty route.** Tasks the planner tags with a given difficulty go straight to a chosen agent, such as `hard` going to Claude. All three are in `internal/pipeline/routing.go`.

## Surviving failure

**Call.** One request to one agent. An attempt contains at least one call, and more when a call fails.

**Retry.** Calling the same agent again after it failed, waiting a little longer each time. This wait is called **backoff**.

**Fallback.** A backup agent used when an agent keeps failing, set in config, for example `{"ergo": "claude"}`.

**Circuit breaker.** After several failures in a row, an agent is taken out of the rest of the run, so relay stops wasting time on a dead service. Retries, fallbacks and the breaker live in `internal/pipeline/resilience.go`.

> The difference between a call and an attempt matters. Retries and fallbacks happen *inside* one attempt, at the call level. They handle infrastructure failures, such as a crash or a 503. The attempt ladder handles quality failures: the agent answered, but the gates rejected the work.

## Measuring

**Instance.** One evaluation task built from a real commit: the code before the commit, the commit message as the task text, the human's fix, and the commit's tests. Defined in `internal/eval/instance.go`.

**Hidden tests.** The commit's tests, which the agent never sees. They are applied after the agent finishes and decide whether it succeeded.

**FAIL_TO_PASS and PASS_TO_PASS.** The tests that must go from failing to passing (the fix worked) and the tests that must keep passing (nothing else broke). Computed by `Classify` in `internal/eval/classify.go`.

**Resolved.** Every FAIL_TO_PASS test passes and every PASS_TO_PASS test still passes. Decided by `Grade` in `internal/eval/grade.go`.

**Solver.** Anything that attempts an instance: relay itself, a single agent, or an oracle.

**Oracle.** A fake solver whose correct score is known. **Gold** applies the human's fix and must score 100%. **Empty** and **delete-tests** must score 0%. If an oracle is wrong, the harness is broken. They live in `internal/eval/oracles.go`.

**Ablation.** Relay with one feature switched off, such as `relay-no-retry`, to measure what that feature contributes.

**Chaos scenario.** Relay with one agent broken on purpose, such as `worker-down`, to measure how it copes. Defined in `internal/eval/chaos.go`.

**False accept.** Relay said the run passed, but the hidden tests say it is wrong. This is the most important number to keep at zero.

## Check yourself

1. Two tasks have no dependencies and a third depends on both. How many waves are there?
2. A worker's endpoint returns a 503 error once, then works. Is that a second attempt?
3. A run's gates pass and the verifier approves, but one planned task failed. Did the run pass?

<details><summary>Answers</summary>

1. Two. The independent tasks run together in wave 1, and the dependent task runs in wave 2.
2. No. It's a retried call inside the same attempt. The attempt count stays at 1.
3. No. Every planned task has to land. Relay used to get this wrong; see [When things fail](05-when-things-fail.md).

</details>

Next: [One run, line by line](03-one-run.md).
