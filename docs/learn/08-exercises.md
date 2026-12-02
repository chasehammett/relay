# 8. Exercises

Learning sticks when you change something and watch what happens. Each exercise says what to do, asks you to **predict the result first**, then shows what actually happens. Every expected result below was produced by running the exercise.

Setup for exercises 1 to 3, from the repository root:

```sh
make build                                       # builds bin/relay
mkdir -p /tmp/ex && cp examples/script-agents/* /tmp/ex/
new_repo() {                                     # an empty git repo to run against
  d=$(mktemp -d); git -C $d init -q -b main
  git -C $d config user.name you; git -C $d config user.email you@example.com
  git -C $d commit -q --allow-empty -m init; echo $d
}
```

## 1. Read a run's files

Run `make demo`, then open the run directory it prints (`details: ...`).

- In `ledger.jsonl`, count the worker's calls.
- In `report.json`, find the `hello` outcome's `attempts`.
- Run `git log --graph --oneline relay/<run-id>/integration` in the demo repo.

**Predict** the call count before you look.

<details><summary>Result</summary>

The worker makes 3 calls: 2 for `hello`, because the first attempt's typo failed the gate, and 1 for `test`. `attempts` is 2. The graph shows two merges, one per task. See [One run, line by line](03-one-run.md).

</details>

## 2. A worker that never gets it right

In `/tmp/ex/worker.sh`, delete the line that handles a retry of `hello` (the one matching `*"TASK hello:"*"ATTEMPT"*`). Now the worker writes the typo every time. Run it:

```sh
bin/relay run -c /tmp/ex/relay.json -C $(new_repo) "add a hello script with a test"
```

**Predict:** how many attempts at `hello`? What happens to `test`? Does the run pass? The scripted verifier always approves when the gates pass. Does that matter?

<details><summary>Result</summary>

```
  [hello] attempt 1 with worker (worker)
  [hello] gates failed (check)
  [hello] attempt 2 with worker (worker)
  [hello] gates failed (check)
  [hello] attempt 3 with worker (worker)
  [hello] gates failed (check)
  [hello] failed after 3 attempt(s)
  wave 2: 1 task(s)
  [test] skipped: dependency hello did not land
round 1: verifier pass=true gates=true unlanded tasks=2: hello.sh and its test are in place and passing
round 2: 2 task(s)
  [r2-fix1] worker failed 3 times in a row; taking it out of this run
  ...
run ...: passed=false gates=true rounds=2
```

- Three attempts, the default `max_attempts`.
- `test` is skipped, because the task it depends on never landed.
- **The verifier says pass, yet the run fails.** Relay requires every planned task to land, so a lenient verifier can't cover for missing work. That is bug #1 from [When things fail](05-when-things-fail.md), fixed and visible.
- In round 2, the failed tasks are requeued as `r2-fix1` and `r2-fix2`. The script worker only recognises the original task ids, so it exits with an error, and after three errors in a row the circuit breaker takes it out of the run. A real model would read the retry instructions instead.

</details>

## 3. A dead worker with a fallback

Create `/tmp/ex/fallback.json`:

```json
{
  "agents": {
    "planner":  { "type": "cli", "command": ["./planner.sh", "{prompt}"] },
    "dead":     { "type": "cli", "command": ["false"] },
    "worker":   { "type": "cli", "command": ["./worker.sh", "{prompt}"] },
    "verifier": { "type": "cli", "command": ["./verifier.sh", "{prompt}"] }
  },
  "roles": { "planner": "planner", "worker": "dead", "verifier": "verifier" },
  "gates": [ { "name": "check", "run": "test ! -f hello.sh || [ \"$(sh hello.sh)\" = hello ]" } ],
  "resilience": { "backoff_seconds": 0.1, "fallbacks": { "dead": "worker" } }
}
```

`false` is a command that always fails, so `dead` is a worker that is down. Restore `worker.sh` first (`cp examples/script-agents/worker.sh /tmp/ex/`), then run with `-c /tmp/ex/fallback.json`.

**Predict:** how many times is `dead` called? Who gets credit for the work in the summary?

<details><summary>Result</summary>

```
  [hello] attempt 1 with dead (worker)
  [hello] dead failed 3 times in a row; taking it out of this run
  [hello] dead unavailable, falling back to worker
  [hello] attempt 2 with dead (worker)
  [hello] dead unavailable, falling back to worker
  [hello] merged
...
  r1 hello        merged     attempts=2 agent=worker
  dead (worker)                calls 3   ok 0
```

`report.json` shows `"resilience": {"call_retries": 2, "fallbacks": 3, "breaker_trips": 1, "agents_tripped": ["dead"]}`.

`dead` is called exactly 3 times: once plus 2 retries, which trips the breaker. After that, relay goes straight to the fallback. The attempt log names the *scheduled* agent (`dead`), but the summary, the ledger and the commit message credit the agent that *did* the work (`worker`). There are still two attempts at `hello`, because the worker's first answer has the typo, which is a quality failure, not an infrastructure one.

</details>

## 4. Write a test: route medium tasks

Add a test to `internal/pipeline` showing that a task tagged `medium` goes to a routed agent while an `easy` task goes to the normal worker. Use the helpers already in the package's tests: `setup` and `static` (`pipeline_test.go`), `writer` (`resilience_test.go`) and `agentsByTask` (`routing_test.go`).

**Hint:** copy the shape of `TestDifficultyRouting` in `routing_test.go`.

<details><summary>A solution</summary>

```go
func TestMediumTasksRouteToKimi(t *testing.T) {
	plan := `{"summary":"s","tasks":[
		{"id":"a","title":"x","instructions":"x","acceptance":"y","difficulty":"medium"},
		{"id":"b","title":"x","instructions":"x","acceptance":"y","difficulty":"easy"}]}`
	f := setup(t, &config.Config{}, static("p", plan), writer().agent("ergo"), nil, static("v", pass))
	f.p.Routes = map[string]agent.Agent{"medium": writer().agent("kimi")}

	rep, err := f.p.Run(context.Background(), "goal")
	if err != nil || !rep.Passed {
		t.Fatalf("passed=%v err=%v", rep.Passed, err)
	}
	got := agentsByTask(rep)
	if got["a"] != "kimi" || got["b"] != "ergo" {
		t.Fatalf("assignment %v", got)
	}
}
```

Run it with `go test -race -run TestMediumTasksRouteToKimi ./internal/pipeline/`. It passes.

</details>

## 5. Add a chaos scenario

Add a scenario where the verifier fails every other call. In `internal/eval/chaos.go`, add one line to `DefaultScenarios`:

```go
	{"verifier-flaky", "verifier", FaultFlaky},
```

Then run `make eval-demo`.

**Predict:** will tasks still resolve? Will relay need retries, fallbacks, or both?

<details><summary>Result</summary>

```
| verifier-down  | 3/3 | 3/3 | 3 | 3 | 0 | 0 | 0 |
| verifier-flaky | 3/3 | 3/3 | 3 | 0 | 0 | 0 | 0 |
Invariant PASS: no injected fault produced a reported success that the hidden tests reject.
```

All three tasks resolve. A flaky verifier needs only retries (3, one per task) and no fallbacks, because the retry succeeds. A dead verifier needs both.

</details>

## 6. Use a real model

Pick whichever you have:

- **Claude Code installed and logged in:** in `examples/script-agents/relay.json`, change the worker to `{"type": "cli", "command": ["claude", "-p", "--permission-mode", "acceptEdits", "--output-format", "json", "{prompt}"], "output": "claude-json"}` and run `make demo`. The scripted planner still hands out the two tasks, but a real model now does the work. (Swapping only the planner would not work: a real planner invents its own task names, which the scripted worker doesn't recognise.)
- **Ollama running locally:** copy `examples/configs/local-only.json`, put the names of models you have pulled into `model_id`, and run `relay run` on a small repository of your own.

**Predict:** how many attempts will `hello` take now? What changes in the summary's `agents:` section?

<details><summary>What to look for</summary>

A real model will usually write `hello.sh` correctly the first time, so `hello` takes one attempt instead of two. With an `openai` or `bedrock` agent, token counts and cost are no longer zero, because those adapters read usage from the API. Claude Code reports tokens and cost too, because `"output": "claude-json"` tells relay to read the JSON reply that `--output-format json` produces. Drop those two settings and the same agent reports $0: relay sees only plain text. Then run `relay view <run-id> -open` and find the worker's calls on the timeline.

</details>

## 7. Use relay on relay

Relay's own repository has gates that work out of the box. With a real worker configured, try:

```sh
relay doctor -c your-config.json
relay run -c your-config.json "add a -json flag to relay doctor that prints the checks as a JSON array"
```

Then review the integration branch the way you'd review a teammate's pull request: `git diff main..relay/<run-id>/integration`. Did it land each task? Did it add a test? Would you merge it?

## Where to go next

- Press Ctrl-C in the middle of a real run, then `relay resume <run-id>`. Compare the tasks in `report.json` before and after: landed tasks are not redone.
- Run `make lint` and `make check`, and read [`docs/DESIGN.md`](../DESIGN.md) for the reasoning behind every decision.
- Mine your own repository with `relay mine -since <date after your models' training cutoff>`, and measure real agents with `relay eval -ablate your-config.json -chaos your-config.json`. See [`docs/EVALUATION.md`](../EVALUATION.md).
