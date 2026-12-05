# 3. One run, line by line

The fastest way to understand relay is to watch one run and ask "which code printed that?" for every line. This page uses the real output of `make demo`.

## The setup

`examples/script-agents/demo.sh` creates an empty git repository and runs:

```sh
relay run -c examples/script-agents/relay.json "add a hello script with a test"
```

The config uses three shell scripts as agents, so you can see exactly what each one does:

- `planner.sh` always returns a plan with two tasks: `hello` (create `hello.sh`) and `test` (create `test.sh`, which depends on `hello`).
- `worker.sh` does the task. **On its first try at `hello` it deliberately writes a typo** (`echo helo`), so you can watch the gate catch it. When its prompt contains `ATTEMPT`, meaning a retry, it writes the correct `echo hello`.
- `verifier.sh` approves if the gates passed.

The gate is one command, called `check`: if `hello.sh` exists, it must print `hello`.

## The output

```
relay run 20261202-195931-2b95f8 from 226fdb149e54
```
`cmdRun` in `cmd/relay/cmd_run.go`. The run ID is the time plus a random suffix (`newRunID`), so two runs can never collide. `226fdb149e54` is the commit relay started from, the **base**. `openRun` has just created the run's workspace, ledger and trace file.

```
planning with planner...
plan: greeting script with a test (2 tasks)
  hello  Add hello.sh  deps=[]
  test  Add test.sh  deps=[hello]
```
`Run` in `internal/pipeline/pipeline.go` calls `PlanOnly` (`planner.go`). It sends the planner the goal and a list of the repository's files, then parses the JSON reply and checks it: unique ids, real dependencies, no cycles. A bad reply gets one retry with the error explained.

```
round 1: 2 task(s)
  wave 1: 1 task(s)
```
`Run` starts round 1 and calls `execute` (`workers.go`). `Waves` (`waves.go`) put `hello` alone in wave 1, because `test` depends on it.

```
  [hello] attempt 1 with worker (worker)
  [hello] gates failed (check)
```
`runTask` gave `hello` its own git worktree (`NewTask` in `internal/workspace/repo.go`). Then `attempt` called the worker, which wrote the typo, and ran the gates (`gates.Run`). The check failed. Its output becomes **feedback** for the next attempt.

```
  [hello] attempt 2 with worker (worker)
  [hello] merged
```
The second attempt's prompt included the failure, built by `workerPrompt` in `prompts.go`, which adds an `ATTEMPT 2` section. The worker fixed the typo, the gate passed, and `attempt` committed the work in the task's worktree, then merged it into the integration branch (`Commit` and `Merge` in `repo.go`).

```
  wave 2: 1 task(s)
  [test] attempt 1 with worker (worker)
  [test] merged
```
Wave 2 starts from the integration branch as it is *now*, so `test`'s worktree already contains `hello.sh`. That is what dependencies buy you.

```
round 1: running gates on merged result
round 1: verifying with verifier
round 1: verifier pass=true gates=true unlanded tasks=0: hello.sh and its test are in place and passing
```
Back in `Run`. The gates run again, this time on everything merged together, and then `verify` (`verifier.go`) shows the verifier the goal, the plan with each task's outcome, the gate results and the diff. A diff over 80 KB is shortened fairly: every changed file is listed and gets a share of the space, so one huge file cannot hide the others. All four pass conditions hold, so the run passes.

```
run 20261202-195931-2b95f8: passed=true gates=true rounds=1
tasks:
  r1 hello        merged     attempts=2 agent=worker
  r1 test         merged     attempts=1 agent=worker
...
agents:
  planner (planner)            calls 1   ok 1   tokens 0/0  $0.0000  0s
  verifier (verifier)          calls 1   ok 1   tokens 0/0  $0.0000  0s
  worker (worker)              calls 3   ok 3   tokens 0/0  $0.0000  0s
```
`printSummary` in `cmd_run.go`. The worker made 3 calls: two for `hello` and one for `test`. Script agents report no tokens or cost. Bedrock and OpenAI-compatible agents fill both in.

```
review:  git diff 226fdb149e54..relay/20261202-195931-2b95f8/integration
merge:   git merge relay/20261202-195931-2b95f8/integration
```
Relay never merges into your branch. These two commands are for you.

## What the run left behind

**Branches.** One per task, plus the integration branch:

```
relay/20261202-195931-2b95f8/hello
relay/20261202-195931-2b95f8/integration
relay/20261202-195931-2b95f8/test
```

**History.** Each task is one commit, merged with `--no-ff`, so every task is one reviewable merge:

```
*   e5d7bdf demo: Merge relay task test: Add test.sh
|\
| * 51f1dac demo: Add test.sh
|/
*   f61ce9a demo: Merge relay task hello: Add hello.sh
|\
| * bad7939 demo: Add hello.sh
|/
* 226fdb1 demo: init
```

The author is `demo`, the repository's own git identity, not a bot. The commit message records which agent did the work:

```
Add hello.sh

Agent: worker completed relay task hello (run 20261202-195931-2b95f8, attempt 2)
```

**Run files** in `.relay/runs/<run-id>/`. relay adds `.relay/` to git's exclude list, so these never show up in `git status`.

- `report.json`: the plan, every task's outcome, the verdict, and resilience counts. It is the same `Report` struct that `Run` returns.
- `ledger.jsonl`: one line per agent call, for example:
  `{"role":"planner","agent":"planner","attempt":1,"duration_ms":3,"in_tokens":0,"out_tokens":0,"cost_usd":0,"ok":true}`
- `trace.jsonl`: an OpenTelemetry trace. Its spans nest like this:

```
invoke_workflow relay
├── plan planner
│   └── invoke_agent planner
├── relay.task hello
│   ├── invoke_agent worker      (attempt 1)
│   ├── relay.gate check         (failed)
│   ├── invoke_agent worker      (attempt 2)
│   └── relay.gate check         (passed)
├── relay.task test
│   ├── invoke_agent worker
│   └── relay.gate check
└── relay.verify
    ├── relay.gate check
    └── invoke_agent verifier
```

Send that trace to Jaeger, Grafana or Datadog (set `OTEL_EXPORTER_OTLP_ENDPOINT`) and you get this tree as a timeline.

## Try it

Run `make demo`, then open the `report.json` it points to. Find the `hello` outcome. What are `attempts`, `agent` and `route`, and why?

<details><summary>Answer</summary>

`attempts` is 2, because the gate rejected the first try. `agent` is `worker`, because no fallback was needed. `route` is `pool`, because the task had no difficulty tag, so it went to the normal worker pool, which here is just one worker.

</details>

Next: [Code tour](04-code-tour.md).
