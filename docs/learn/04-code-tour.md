# 4. Code tour

Relay is about 7,900 lines of Go, not counting tests. This page is the map: what each package is for, how a `relay run` flows through them, and where to look when you want to change something.

## The packages

```
cmd/relay/            the command-line tool: one file per command
internal/
  agent/              the Agent interface and the three adapters
  config/             relay.json: schema, validation, building agents
  pipeline/           the orchestrator: plan, run tasks, verify
  workspace/          git worktrees and the integration branch
  gates/              runs your build and test commands
  ledger/             records every agent call
  telemetry/          OpenTelemetry tracing
  eval/               the measurement harness
  agentspec/          export to Oracle's Agent Spec format
  doctor/             preflight checks for relay doctor
  view/               the HTML run timeline for relay view
  github/             pull requests for relay pr
  tune/               routing advice for relay tune
```

Everything is under `internal/`, which in Go means other projects can't import it. Relay is a tool, not a library, so this keeps its insides free to change.

The dependencies point one way. `agent`, `workspace`, `ledger` and `telemetry` import nothing else from relay. `pipeline` builds on them, `eval` builds on `pipeline`, and `cmd/relay` wires everything together. Nothing points back up, which Go enforces: it refuses to compile import cycles.

```
cmd/relay
 └─► eval
      └─► pipeline
           ├─► config ─► agent
           ├─► gates ──► config, telemetry
           └─► workspace, ledger, telemetry
```

The tools around the pipeline sit on the side: `view` and `github` read a pipeline report, `tune` reads eval results, and `doctor` reads the config. None of them is imported by the pipeline itself.

## A `relay run`, top to bottom

```
main                                  cmd/relay/main.go
└─ cmdRun                             cmd/relay/cmd_run.go
   ├─ newPipeline                     load config, build agents (config.BuildRoles)
   ├─ openRun                         workspace.Open, ledger.Open, telemetry.Setup
   └─ Pipeline.Run                    internal/pipeline/pipeline.go
      ├─ PlanOnly                     planner.go: ask, parse, validate, retry once
      └─ for each round:
         ├─ execute                   workers.go: tasks in waves, in parallel
         │  └─ runTask                worktree per task, pick workers (workerSchedule)
         │     └─ attempts            the ladder: worker tries, then escalation
         │        └─ attempt          call agent → gates → commit → merge
         │           └─ call          resilience.go: retries, fallback, breaker
         │              └─ callOnce   budget check, trace span, ledger entry
         ├─ gates.Run                 on the merged result
         ├─ verify                    verifier.go
         └─ fixTasks                  findings and unlanded tasks → next round
```

When you're lost, find your place in this tree.

## Package by package

### `internal/agent`: talking to models

- `agent.go` defines the `Agent` interface (`Name`, `Run`) and the `Request` and `Result` types. `Func` turns a plain function into an agent, which is how the tests build fake agents in one line.
- `cli.go` runs any command. `{prompt}` is replaced with the prompt only when it is a whole argument on its own, so prompt text can never be run as shell code.
- `bedrock.go` and `openai.go` drive raw models through a **tool loop**: send the prompt, the model asks to call a tool, relay runs it, sends back the result, and repeats until the model stops asking.
- `tools.go` holds those tools (`list_files`, `read_file`, `write_file`, and the opt-in `run_command`), all confined to the task's folder by `safePath`, which also refuses symlinks that point out of it.

### `internal/pipeline`: the orchestrator

Start with `doc.go`, a map of every file. The important functions are in the tree above. Two you will read most often:

- `Run` (`pipeline.go`): the round loop and the pass decision.
- `attempt` (`workers.go`): one try at one task. It returns one of four results: `attemptLanded`, `attemptRetry` (with feedback), `attemptConflict` (redo on the new tip), or `attemptStop`.

### `internal/workspace`: git

`Open` records the base commit and creates the integration branch and its worktree. `NewTask` makes a worktree for a task, branched from the integration tip. `Commit` and `Merge` do what they say; a merge conflict is aborted and reported as `ErrConflict`. All git operations that change repository metadata share one mutex: parallel `git worktree` calls collide on git's lock files otherwise. See [When things fail](05-when-things-fail.md) for that bug's story.

### `internal/config`: the config file

`Load` reads JSON and fills in defaults. `Validate` (`validate.go`) has one function per section, so a broken config always gives the same, specific message. `BuildRoles` (`build.go`) creates each named agent once and shares it across roles.

### `internal/eval`: measurement

Start with `doc.go`, which lists its files by stage: dataset, grading, solvers, results. [Measuring it](06-measuring.md) covers this package.

## Where to look when you want to...

| change | look at |
|---|---|
| what the planner, worker or verifier is told | `internal/pipeline/prompts.go` |
| when a run counts as passed | `Run` in `internal/pipeline/pipeline.go` |
| how many attempts, retries, rounds | `relay.json`; defaults in `internal/config/config.go` |
| which worker gets a task | `workerSchedule` in `internal/pipeline/routing.go` |
| retry timing and fallbacks | `call` and `backoff` in `internal/pipeline/resilience.go` |
| add a new kind of agent | implement `Agent`; add a case to `Build` in `internal/config/build.go` |
| the tools API models can use | `toolSpecs` and `execTool` in `internal/agent/tools.go` |
| what goes in the eval report | `internal/eval/report.go` and its `report_*.go` siblings |
| a new chaos scenario | `DefaultScenarios` in `internal/eval/chaos.go` |
| what `relay doctor` checks | `Run` in `internal/doctor/doctor.go` |
| how the run timeline looks | `Render` in `internal/view/render.go` |
| what resume redoes | `pendingTasks` in `internal/pipeline/resume.go` |
| the tools other agents see over MCP | `newMCPServer` in `cmd/relay/cmd_mcp.go` |

## How the tests are organised

Tests sit next to the code they test (`workers.go` and `pipeline_test.go` are neighbours). Most pipeline tests use a real git repository and fake agents built with `agent.Func`, so they test real behaviour without calling any model. The clearest ones to read first:

- `internal/pipeline/pipeline_test.go`: `TestHappyPathWithRetryAndDependencies`, the run from page 3 as a test.
- `internal/pipeline/resilience_test.go`: each test breaks one agent and checks the outcome.
- `cmd/relay/main_test.go`: builds the real binary and runs it end to end.

Next: [When things fail](05-when-things-fail.md).
