# The software factory

`relay run` takes one goal through one pipeline. The factory sits on top of it. It takes a queue of **work items** through a **blueprint** of **stations**. Each station has its own role and model, and every station has a limit on how much work it holds at once. When a station rejects an item, the item goes back for rework, and the rework can go to a stronger model. One `relay serve` runs the line and a web control panel. It can run on a laptop, on your own GPU box, or on a rented VPS.

![The line: stations as columns, work items as cards](img/factory-line.png)

## Run the demo (no GPU, no keys)

```sh
go build -o bin/relay ./cmd/relay
RELAY=$PWD/bin/relay sh examples/factory-demo/demo.sh   # opens http://127.0.0.1:7070
```

![The line working: live tool calls on each card, the floor activity feed, a review sending builds back](img/factory-live.gif)

The demo starts a scripted stand-in for an open model ([`examples/fakemodel`](../examples/fakemodel/main.go)), behind the same OpenAI-compatible API that vLLM and Ollama serve. It makes a scratch repository, queues three items, and serves a line of eight stations ([`relay-open.json`](../examples/factory-demo/relay-open.json)). Every station runs through relay's own harness, so you see what a real line shows:
- tool calls on the cards and in the floor activity feed
- a tool call the model wrote as text, then repaired
- the gate checked inside the worker's call

The `build` station is the real relay pipeline. The reviewer fails every item's first build once, so each item goes back to `build`, and the cascade gives the second attempt to `local-big`. Approve the plans from the inbox to let the builds start.

`examples/factory-demo/headless.sh` runs the same line without the panel. It uses shell stand-ins and needs nothing but the binary, and CI runs it.

## Concepts

| Word | In relay | Where |
| --- | --- | --- |
| Work item | One feature, bug or chore, with its history, documents and branch | `Item` in `item.go` |
| Blueprint | The ordered stations in `relay.json` under `factory` | `Factory` in `internal/config/factory.go` |
| Station | One step: `agent`, `relay`, `gate` or `human` | `Stage` in `internal/config/factory.go` |
| Foreman | The scheduler: WIP limits, rework, andon | `Foreman` in `foreman.go` |
| Cascade | Cheap model on the first visit, stronger ones on reworks | `AgentFor` in `internal/config/factory.go` |
| Andon | Stops the line after N items fail in a row | `count` in `foreman.go` |
| Playbook | A station's standing instructions, from zstack or built in | `ResolvePlaybook` in `playbook.go` |
| Harness | The agent loop driving a station's model: relay's own, Claude Code or Codex | [HARNESS.md](HARNESS.md) |

### Station kinds

- **agent**: one call to one agent. The agent runs in a throwaway checkout of the item's code. It sees the item, the documents from earlier stations, and the diff so far. Its answer is the station's document. With `"pass": "verdict"`, the answer must end with `VERDICT: PASS` or `VERDICT: FAIL`. An answer with no verdict line counts as a station error, never as a pass.
- **relay**: the full planner → workers → verifier pipeline. The goal is the item plus every earlier station's document. A rework starts from the previous attempt's integration branch, with the feedback added to the goal. Each run is an ordinary relay run in `.relay/runs/<id>/`, so `relay view` and `relay pr` work on it.
- **gate**: a shell command on the item's code. Exit 0 passes. `{branch}`, `{base}` and `{item}` are filled in, shell-quoted.
- **human**: the item waits for an operator to approve it or send it back. An operator's note becomes the rework feedback.

### What happens when a station finishes

| Result | What the foreman does |
| --- | --- |
| pass | Moves the item to the next station, or to Done after the last |
| fail | Sends it back to `on_fail` with the station's answer as feedback, up to `max_rework` times (default 2). With no `on_fail`, or past the limit, the item fails |
| error | The station broke (crash, timeout, no verdict). It retries the same station twice, then fails the item |

Failed items in a row count toward the andon (`stop_after_failures`, default 3). When the count is reached, the line stops. Running stations finish, and nothing new starts until an operator restarts the line. A broken model or gate therefore stops early and does not burn through the whole queue. A station that errors is retried after 5 seconds, then after 10, so a model server that is restarting is not hit three times in a second. A failed item can be retried. It goes back to the station where it stopped, with fresh rework and error budgets.

## The blueprint

`relay init -factory` adds the default blueprint, which follows zstack's LARGE route: office hours, spec, plan review, human check, build, review, QA, ship. `relay setup -write` adds it when it creates the config. Edit the blueprint in `relay.json` or on the panel's Blueprint tab. The panel checks every edit before it writes anything.

```json
"factory": {
  "playbooks_dir": "~/zstack/skills",
  "wip": 2,
  "stop_after_failures": 3,
  "stages": [
    { "name": "spec",   "kind": "agent", "agent": "local-small", "playbook": "zstack:spec" },
    { "name": "build",  "kind": "relay", "cascade": ["local-small", "local-big"] },
    { "name": "review", "kind": "agent", "agent": "local-big", "playbook": "zstack:review",
      "pass": "verdict", "on_fail": "build", "max_rework": 2 },
    { "name": "tests",  "kind": "gate", "run": "go test ./..." },
    { "name": "ship",   "kind": "human" }
  ]
}
```

| Key | Meaning |
| --- | --- |
| `agent` | Who works the station. For `relay` stations it replaces `roles.worker`; leave it empty to use the roles |
| `cascade` | Agents for later visits. Visit 1 uses `agent` (or `cascade[0]`), each rework uses the next entry, and the last entry repeats |
| `playbook` | `zstack:<skill>`, a path to a Markdown file, or empty for the built-in playbook named after the station |
| `pass` | `output` (any answer passes) or `verdict` |
| `on_fail` | An earlier station, or this one. Validation rejects a later station |
| `max_rework` | How many times `on_fail` may be taken. Default 2 |
| `wip` | Items this station works on at once. Overrides the line's `wip` (default 2) |
| `run`, `timeout_minutes` | Gate command and its limit (default 30) |

![Editing the blueprint](img/factory-blueprint.png)

### zstack playbooks

`zstack:review` looks for a folder named `review` that holds a `SKILL.md`, then uses that file without its frontmatter. It searches four levels deep under:
- `playbooks_dir`
- the repository's `.claude/skills` and `.agents/skills`
- the same two folders in your home directory

Those are the places zstack installs its skills. The pstack skills in a zstack checkout (`interrogate`, `tdd`, `architect`, ...) resolve from `playbooks_dir`. The gstack stage skills (`office-hours`, `review`, `qa`, `ship`) resolve once zstack's installer has set up gstack. Where nothing is found, relay uses its own short built-in playbook for that station. The panel shows which source each station resolved to, so a missing skill shows up there and does not fail silently.

## Models on your own hardware

```sh
relay setup                 # look at this machine and print a plan
relay setup -write          # write the serving files and add the agents to relay.json
relay setup -list           # the model catalog
relay setup -backend vllm -big qwen3-coder-30b -host 10.0.0.5   # plan for another box
```

relay picks a backend:
- **vLLM** with an NVIDIA GPU and Docker. relay writes `.relay/serve/compose.yaml` with one vLLM server per model, each pinned to its own GPU. vLLM batches requests continuously, so parallel workers and stations share a GPU well. Prefix caching is on.
- **Ollama** everywhere else: a Mac, a CPU-only VPS, or a small GPU. Ollama serves one request per model at a time unless `OLLAMA_NUM_PARALLEL` is set. relay writes `.relay/serve/ollama.env` with that setting and prints the commands to pull the models.

Then relay chooses the models:
- the strongest catalog model that fits becomes `local-big`, which handles reviews and reworks;
- the cheapest one that fits becomes `local-small`, which handles the writing stations and first builds;
- when only one model fits, it takes every station.

Each agent gets `max_concurrency` equal to its server's slots. `max_concurrency` works on any agent: it caps that agent's calls in flight across every role and station. Its limiter is `Limited` in `limited.go`. It keeps a local server's batch full without queueing requests behind it. The panel's Models tab shows the same plan and writes it with one button. It never starts or stops servers.

**Prefix caching.** Every station's prompt starts with the playbook and the station's rules, then the item. The start of the prompt is therefore the same for every item at that station, and vLLM reuses its cached prefix. `TestStationPromptsShareAPrefix` holds this in place.

![Models and hardware](img/factory-models.png)

The catalog, with sources for every figure, is in [MODELS.md](MODELS.md).

## The control panel

```sh
relay serve                           # http://127.0.0.1:7070, no token on loopback
relay serve -addr 0.0.0.0:7070        # on a VPS: prints a link that carries a generated token
relay factory add -d "details" "Add rate limiting"          # from a terminal
relay factory ls -server http://127.0.0.1:7070              # talk to a running serve
```

The panel has five pages. Number keys `1` to `5` switch between them, `N` adds a work item, and `Esc` closes things. The lamp in the sidebar shows whether the line is running, idle or stopped; click it to stop or start the line.

- **Line**:
  - Counts across the top: items at work now, items waiting for you, queued, shipped today, done with no rework, and spend.
  - An inbox of every item waiting for your decision.
  - A column for each station. Each column shows its kind, who works it, a meter of its WIP slots, its pass rate, its average time, and how often its work was sent back.
  - Each card shows its station progress. A running card also shows its latest step as it happens: the tool call, the gate, or the pipeline's state change.
  - The **floor activity** feed streams every station's steps across the line.
- **Item** (click any card): the history of every visit, with its harness, agent, time, cost and tokens. The **Documents** tab renders each station's write-up, the **Diff** tab shows the code change so far, and the **Live** tab shows that item's steps as a terminal log. You can approve, send back, retry or cancel the item here too.
- **Console**: one agent on one task, through the same harness as `relay agent`. Each run gets a new branch from HEAD (`relay/console/<id>`) in its own worktree, so your checkout and the line are never touched. Each run streams:
  - every tool call, repair, compaction and gate check, live
  - the answer
  - the harness stats
  - the committed diff, with the git commands to review and merge it
- **Blueprint**: a diagram of the line, with the rework paths drawn as arcs, above the editor for stations, agents, cascades, playbooks, rework targets and limits.
- **Models**: agents with their model, harness, context window and slots. Also the roles inside a relay build, and the plan for this machine with its GPUs, servers and commands.
- **Stats**:
  - items done, failed and active, lead time, cost per item done, and the share done with no rework
  - charts of time per visit and visits per station
  - a pass rate and a **sent back** count for each station, and for each station, agent and harness. Sent back counts passes that a later station overturned.

  The sent-back count is the number for picking a cascade. A cheap model with a high pass rate that is often sent back is not as cheap as it looks.

The panel is dark by default and follows your system's light mode.

![The console: a harness run streamed live, then its stats, answer and diff](img/console.png)

![An item's history: the review failed the first build, the rework went to local-big](img/factory-item.png)

![The Diff tab](img/factory-diff.png)

![Stats per station, agent and harness](img/factory-stats.png)

While `relay serve` runs, it owns the line (`.relay/factory/lock`). `relay factory ... -server URL` sends commands to it, and `RELAY_TOKEN` supplies the token when one is set.

## Desktop app

`relay desktop` opens the same panel in a native window. It starts its own server on a random loopback port, with a fresh token, and a system webview opens it. The webview is WebKit on macOS and Linux, and WebView2 on Windows. The window needs cgo, so it is a separate build:

```sh
go build -tags desktop -o relay-desktop ./cmd/relay   # macOS and Windows: no extra packages
```

On Linux, install the GTK and WebKit development packages. The webview library asks pkg-config for `webkit2gtk-4.0`. Ubuntu 24.04 ships only 4.1, whose API the library also builds against, so give 4.1's file the 4.0 name:

```sh
sudo apt install libgtk-3-dev libwebkit2gtk-4.1-dev
mkdir -p ~/.pc && cp "$(pkg-config --variable=pcfiledir webkit2gtk-4.1)/webkit2gtk-4.1.pc" ~/.pc/webkit2gtk-4.0.pc
PKG_CONFIG_PATH=~/.pc go build -tags desktop -o relay-desktop ./cmd/relay
```

A binary named `relay-desktop` opens the window when started with no arguments, so it works from a double-click. `cmd_desktop.go` holds the window, and `cmd_desktop_stub.go` tells a normal build where to find it. CI builds the desktop binary on Linux.

## Security

- **Binding.** The panel binds to loopback by default. Any other address gets a generated token unless you set one. Every `/api` call must carry it as a Bearer header. The UI keeps the token in `sessionStorage` and sends it as a header, never as a cookie, so another site cannot make calls on your behalf.
- **Page.** The page has a strict CSP (`script-src 'self'`, no inline scripts or styles, `frame-ancestors 'none'`). All item text is inserted as text, never as HTML.
- **Secrets.** API keys stay in the environment, and the panel shows only the variable's name. Header values are never sent to the panel. An edit that sends the placeholder back keeps the stored value (`TestConfigEditsValidateBeforeWriting`).
- **Inputs.** Item artifacts are read by plain file name only, and names that try to leave the item's folder are refused.
- **Console.** Console runs never write to your checkout: each one works in its own worktree under `.relay/console/` and commits to its own branch.
- **Station output.** Station prompts mark item text, documents and diffs as data, not instructions. Station output passes through the same secret redaction as relay runs.
- **Model servers.** The vLLM and Ollama servers have no authentication. relay's compose file binds them to `127.0.0.1`. When relay and the GPU box are different machines, reach the box over an SSH tunnel or a private network.
- **A public VPS.** Put TLS in front of `relay serve` (Caddy or nginx), or use an SSH tunnel: `ssh -L 7070:127.0.0.1:7070 vps`.

## Testing

- `internal/factory/factory_test.go` runs the line on real git repositories with scripted agents. It covers:
  - the whole line (`TestItemWalksTheLine`)
  - rework through the cascade (`TestReworkEscalatesThroughTheCascade`)
  - the rework limit (`TestReworkLimit`) and the andon (`TestAndonStopsTheLine`)
  - station errors (`TestStationErrorsAreRetriedThenFail`)
  - missing verdicts (`TestMissingVerdictIsNotAPass`)
  - gates as feedback (`TestGateFailureIsFeedback`)
  - human rejection (`TestHumanRejectReworks`)
  - WIP limits (`TestWIPLimit`)
  - cancellation (`TestCancelStopsARunningStage`)
  - crash recovery and the lock (`TestStoreRecoversAndLocks`)
  - the real pipeline as a station (`TestRealRelayStage`)
- `internal/server/server_test.go` drives the API: tokens, the item lifecycle, config edits that must validate before they write, the event stream, the hardware plan, console runs on their own branch (`TestConsoleRunsOnItsOwnBranch`), and item diffs and live activity (`TestItemDiffAndActivity`).
- `internal/models/models_test.go` covers hardware detection, backend and model choice, and config merging that keeps unknown keys and never overwrites an agent by accident.
- The panel itself was checked in a real browser (Playwright, Chromium) against the demo. Every page, the item drawer's four tabs and a console run were captured, and the browser logged no errors or Content Security Policy violations.

## Known limitations

- One process owns a line. There is no multi-user login: a token is one shared operator.
- WIP limits are per station, not per GPU. `max_concurrency` on each agent is what protects a model server.
- No benchmark has measured whether a cascade of open-weight models beats one strong model on cost per resolved item. `relay eval` measures single runs; the factory's Stats tab records the numbers a benchmark would need.
- The catalog's memory figures are planning guides from the sources in [MODELS.md](MODELS.md), not measurements on your hardware.
