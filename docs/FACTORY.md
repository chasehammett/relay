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

The panel calls a `relay` station a build, a `gate` a check and a `human` an approval. These are the names in `relay.json`:

- **agent**: one call to one agent. The agent runs in a throwaway checkout of the item's code. It sees the item, the documents from earlier stations, and the diff so far. Its answer is the station's document. With `"pass": "verdict"`, the answer must end with `VERDICT: PASS` or `VERDICT: FAIL`. A model that leaves the line off is asked for it in the same conversation, up to twice; an answer still without one counts as a station error, never as a pass.
- **relay**: the full planner → workers → verifier pipeline. The goal is the item plus every earlier station's document. A rework starts from the previous attempt's integration branch, with the feedback added to the goal. Each run is an ordinary relay run in `.relay/runs/<id>/`, so `relay view` and `relay pr` work on it.
- **gate**: a shell command on the item's code. Exit 0 passes. `{branch}`, `{base}` and `{item}` are filled in, shell-quoted. With `"min_coverage": 80` it also reads the total coverage the command printed and fails under it.
  A check runs code an agent wrote, so it sees only PATH, HOME, locale, proxy and toolchain variables, never your API keys or tokens. Name any others it needs in `"env"` (`TestGatesCannotReadKeys`). This is not a sandbox: the command still runs as you.
- **publish**: pushes the item, opens a pull or merge request and waits for CI on that exact commit. A red build goes back to `on_fail` with the failing jobs and the end of their logs. With `"merge": true` it merges once CI passes.
- **human**: the item waits for an operator to approve it or send it back. An operator's note becomes the rework feedback.

### What happens when a station finishes

| Result | What the foreman does |
| --- | --- |
| pass | Moves the item to the next station, or to Done after the last |
| fail | Sends it back to `on_fail` with the station's answer as feedback, up to `max_rework` times (default 2). With no `on_fail`, or past the limit, the item fails |
| error | The station broke (crash, timeout, no verdict). It retries the same station twice, then fails the item |

Failed items in a row count toward the andon (`stop_after_failures`, default 3). When the count is reached, the line stops. Running stations finish, and nothing new starts until an operator restarts the line. A broken model or gate therefore stops early and does not burn through the whole queue. Agent stations follow the `resilience` settings like relay stages do: a call that fails with a 429, a 5xx or a timeout is retried `call_retries` times with backoff (honouring `Retry-After`), then handed to the agent `fallbacks` names, chains followed, and the visit records the agent that actually answered. Only after that is it a station error. A station that errors is retried after 5 seconds, then after 10, so a model server that is restarting is not hit three times in a second. A failed item can be retried. It goes back to the station where it stopped, with fresh rework and error budgets.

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
| `panel`, `quorum` | Several agents work the station at once and vote; see below |
| `lessons` (line) | Record why work was sent back and show the station the recent reasons; see below |

### Review panels

A panel runs one station with several agents at once, each in its own checkout of the item's code, and combines their verdicts:

```json
{ "name": "review", "kind": "agent", "panel": ["local-big", "claude", "gpt"], "quorum": "majority",
  "playbook": "zstack:interrogate", "on_fail": "build" }
```

- `quorum` is `all` (the default: every panelist must pass), `majority`, or `any`.
- A panel always judges by verdict, and replaces `agent` and `cascade`.
- The station's document holds every review and the tally; the rework gets every failing reviewer's points as feedback.
- A panelist that errors does not vote. With quorum `all`, an error makes the visit an error, so the station is retried instead of passing on fewer reviews than you asked for (`TestPanelErrorIsRetriedNotPassed`).
- The cost is every panelist's, and the Stats page shows the panel as one row with harness `panel`.

This is pstack's arena and interrogate idea as a station: different models catch different real bugs, and the line keeps every verified finding instead of one reviewer's list.

### Lessons

With `"lessons": true` on the factory, every rework records the failing station's specific points (its list items, or its first sentence) against the station the item went back to. The next time that station starts any item, its prompt lists the recent points under "Lessons from earlier rework on this line", after the playbook so the prompt's start stays the same for prefix caching. Relay stations get them in the build goal.

Lessons are kept in `.relay/factory/lessons.jsonl` (the last 500), listed newest first by `relay factory lessons [-stage build]`, shown on the Stats page, and mirrored to `LESSONS.md` in the vault. It is astack's compound step done by the line itself: a mistake the line was told about once should not cost a rework on the next item. `TestLessonsReachTheNextItem` checks that a review's points reach the second item's build.

### The blueprint as a graph

Stations are nodes; the line's order gives the forward edges and `on_fail` the rework edges back.

```sh
relay factory graph               # Mermaid flowchart
relay factory graph -format dot   # Graphviz
relay factory lint                # exits non-zero on warnings, so it can gate CI
```

`lint` warns about shapes that run but are probably not what you meant:
- a station that can fail (a gate, a verdict, a panel) with no `on_fail`, so one failure fails the item;
- a station after the build whose rework goes back past no build, so the same code is judged again (reworking documents before the build is fine);
- `on_fail` on a station whose pass rule is `output`, which never fails;
- a gate first on the line, which checks the starting commit;
- no relay station at all, so nothing writes code;
- quorum `any`, which lets one lenient reviewer overrule the rest.

The Blueprint page shows the same warnings above the diagram. Every example config is lint-clean (`TestExampleConfigsAreValid`).

![Editing the blueprint](img/factory-blueprint.png)

### Skills

Relay ships with 129 skills, so nothing has to be installed: the four zstack packs (gstack, pstack, astack, mstack), zstack's own router, and ICM Architect. A station uses a skill in two ways:

- `"playbook": "pstack:interrogate"` makes the skill the station's instructions.
- `"skills": ["pstack:tdd", "pstack:unslop"]` adds skills beside the playbook, on agent and relay stations.

The Skills page lists them all, shows each one's text and puts it on a station. `relay skills` lists them in the terminal, and `relay skills pstack:tdd` prints one.

A reference such as `zstack:review` is looked up in this order:
- the folder set in `playbooks_dir`
- the repository's `.claude/skills` and `.agents/skills`, then the same two folders in your home directory
- relay's own short playbook of that name (`office-hours`, `spec`, `autoplan`, `review`, `qa`, `ship`, `blast-radius`, `interrogate`, `compound`)
- the bundled packs

Naming a pack (`gstack:review`) takes that pack's skill and skips the rest. The panel shows which source each station resolved to.

Three limits to know:
- Relay gives a station the skill's instructions, never its scripts. Many gstack skills also call gstack's own tools; those are marked, and the station is told to follow the method and skip the commands.
- A skill is cut at 24,000 characters (12,000 when added beside a playbook), so one skill cannot fill a small model's context.
- Skills are text that steers an agent, so read ones you did not write. The Skills page flags a few known tricks (piping a download into a shell, credential files, hidden characters, "ignore previous instructions"). No flag does not mean safe.

`scripts/bundle_skills.py` rebuilds the bundle from pinned commits.

## GitHub and GitLab

Relay works on a git repository on your computer, and talks to its host through the `origin` remote. The desktop app can also clone one from its address.

- **Issues in.** The Repo page lists open issues; tick some and queue them. An issue is queued once.
- **Issues by label.** Set a label on the Repo page (`"intake": {"label": "relay"}` in the blueprint) and relay queues issues that carry it, checking every two minutes. Only people the project trusts can add labels, so adding the label is the decision to build.
- **Changes out.** On a finished item, **Send to GitHub or GitLab** pushes its branch and opens a pull or merge request with what each station said, closing the issue it came from. An unfinished item opens as a draft.

In the terminal: `relay factory issues`, `relay factory import 12 15` and `relay factory pr <id>`.

To sign in, run `gh auth login` or `glab auth login`, or set `GITHUB_TOKEN` or `GITLAB_TOKEN`. For a self-hosted GitLab set `GITLAB_HOST`; for GitHub Enterprise set `GITHUB_SERVER_URL`. A token is only sent to the host it belongs to (`TestTokenStaysWithItsHost`). Pushing uses your normal git credentials.

## Workflows: from tests to a merged change

The Workflows page reads what the repository is built with (Go, Node, Python or Rust) and offers stations to add with one click: tests, test coverage with a minimum, lint, a dependency scan, and **Publish**. Each one that can fail sends the item back to the build station with the output. `relay factory workflows` lists the commands it found.

**Publish** adds a `publish` station at the end of the line, after your own decision if the line has one. Take the human station off for a line that goes from issue to merged change by itself. What it will and will not do:

- It merges only with `"merge": true`, only the commit CI tested, and only after at least one check passed (`TestPublishMergesTheTestedCommitOnly`). If no check runs within 90 seconds, or all of them were skipped, the change stays open for you.
- It leaves the merge to you when the change edits CI files or `relay.json`, since those decide what passes (`TestPublishLeavesCIChangesToYou`).
- Branch protection still applies. When the host refuses the merge, the change stays open and the item says why.
- It waits up to an hour for CI (`timeout_minutes`).

**CI and runners.** If the repository has no CI, the page writes `.github/workflows/ci.yml` or `.gitlab-ci.yml` with the same commands, for the host's runners or your own (`self-hosted`). It never changes a CI file that exists. Commit the file to your main branch so new items start with it. Relay writes the file; you register the runner in GitHub's or GitLab's settings. In the terminal: `relay factory ci`, then `relay factory ci write`.

On GitLab, relay follows the pipeline for the pushed commit. Merged results pipelines test a different commit, so with those turned on relay leaves the merge to you.

## The vault: the line as an ICM workspace

The line writes itself out to `.relay/vault/` as plain Markdown, following ICM (Interpretable Context Methodology, "folder structure as agent architecture", Van Clief and McDermott, arXiv:2603.16021): numbered folders carry order, each folder has a small catalog note that points down, and the root `AGENTS.md` is the entry point.

```
.relay/vault/
  AGENTS.md                 the entry: what this is and how to walk it
  LESSONS.md                why work was sent back, newest first
  line/line.md              catalog: the stations in order, the Mermaid diagram, lint warnings
  line/03-review.md         one note per station: kind, who works it, where pass and fail go
  agents/agent-claude.md    one note per agent: model, harness, the stations it works
  items/items.md            catalog: every item, status, station, cost
  items/<id>/<id>.md        the item: properties, where it is, feedback, its sequence
  items/<id>/03-review-1.md one note per visit, numbered in the order they ran, with the document
```

Every note has YAML properties (`tags: [relay/item, status/done]`, `stage`, `cost_usd`, ...) and links with `[[wikilinks]]`, so Obsidian shows it as a graph and can query it. An agent with no memory of the run can do ICM's walk test: open `AGENTS.md`, follow the catalogs, and read any item's documents in order. `TestVaultIsAWalkableWorkspace` checks the shape and that every wikilink resolves.

The vault is a mirror. The store under `.relay/factory/` stays the source of truth; the vault is rewritten as items move (`relay factory vault` rewrites all of it) and is safe to delete. Notes are written atomically and only when they change.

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

The panel has ten pages in three groups: do the work, look at it, set it up. Number keys `1` to `9` switch between them, `N` adds a work item, `⌘K` (or `Ctrl+K`, `⌘P`) opens the command palette, `⌘O` opens a quick switcher over every file in the vault and the repository, and `Esc` closes things. The lamp in the sidebar shows whether the line is running, idle or stopped; click it to stop or start the line.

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
- **Files**: an Obsidian-style explorer over two roots, the vault and the repository.
  - A folder tree with a filter, and tabs (⌘-click opens a new one).
  - A reading view for Markdown: properties, callouts (`> [!warning]`), task lists, tags, highlights, and `[[wikilinks]]` and relative links that open the note they point at. Unresolved links are dimmed. A source toggle shows the raw text; other files show with line numbers.
  - A right pane with the note's outline, its backlinks and outgoing links, its tags, and a local graph of its neighbours.
  - A left sidebar with four panes, as in Obsidian:
    - **Files**: the tree.
    - **Search** (⌘⇧F): every word must appear; `#tag` or `tag:x` matches a tag and its children, `path:x` a folder. Hits list notes first, with each matching line and its number; a click opens the file at that line and flashes it.
    - **Tags**: every tag, nested by `/`, with counts. A click searches for it.
    - **Bookmarks**: files starred with the star beside the path, kept in your browser.
  - Hovering a `[[link]]` or a backlink shows the note in a preview card; `[[note#Heading]]` previews just that section.
  - `![[note]]` and `![[note#Heading]]` embed the note inline, two levels deep at most, never itself.
  - A status bar with backlinks, words and characters (lines and bytes for other files), and buttons to hide either sidebar. Hidden sidebars stay hidden.
  - The drawer's **Open in vault** jumps from an item to its note.
- **Graph**: a force-directed graph with three views:
  - **Line**: stations with their pass and rework edges, the agents that work them, the items and where they are, and the files each recent item changed, so items that touch the same code meet.
  - **Notes**: the vault's or the repository's Markdown notes and the links between them, with unresolved links as ghost nodes, coloured by what each note is (station, agent, item, visit, catalog).
  - **Folders**: the file structure, folders linked to what they hold.

  Hover lights a node's neighbours and dims the rest; drag, pan and scroll to zoom; click opens the note, the item or the page. A side panel has search, filters, the colour groups and the force settings.

  The graph is live. A node at work pulses and a comet runs along each link that carries the work. When an item moves on, a light crosses from its old station to the new one: orange forward, red for rework. An amber ring means the item is waiting for you.

  How much it says follows the zoom (wheel, pinch, `+` and `-`, or the bar at the bottom). **Summary** folds each region into one bubble with its totals; click one to fly in. **Map** shows every node. **Detail** opens a card on each node, with the first lines of a note. Hover a node, or tap it, to expand it at any zoom. With Reduce Motion on, the glow stays and the movement stops.
- **Blueprint**: a diagram of the line, with the rework paths drawn as arcs, the lint warnings, and the editor for stations, agents, cascades, panels, playbooks, rework targets, limits and lessons. **Copy Mermaid** copies the saved blueprint as a flowchart.
- **Models**: agents with their model, harness, context window and slots. Also the roles inside a relay build, and the plan for this machine with its GPUs, servers and commands.
- **Skills** and **Repo**: the skill library, and issues and changes on GitHub or GitLab; see above.
- **Stats**:
  - items done, failed and active, lead time, cost per item done, and the share done with no rework
  - charts of time per visit and visits per station
  - a pass rate and a **sent back** count for each station, and for each station, agent and harness. Sent back counts passes that a later station overturned.

  The sent-back count is the number for picking a cascade. A cheap model with a high pass rate that is often sent back is not as cheap as it looks.
  - the latest lessons, with a link to `LESSONS.md`

The panel is laid out like Obsidian, with a left ribbon, tabs and a graph view. It has six themes: Void (the default), Eclipse (true black), Abyss (teal), Daylight, Obsidian and Amber. Switch with the Theme button or the command palette. Fonts and icons are in the binary, so it looks the same offline. The choice is kept in the browser.

![Files: a visit note in the vault, with its properties, the panel's reviews, backlinks and a local graph](img/files.png)

![Files: search for "redirect", with the matching lines; the hit opens and flashes](img/files-search.png)

![Files: a repository note with a callout, an embedded README, a highlight and tasks](img/files-embed.png)

![Files: hovering a wikilink previews the note](img/files-preview.png)

![Graph: the vault's notes, coloured by station, agent, item and visit](img/graph.png)

![The console: a harness run streamed live, then its stats, answer and diff](img/console.png)

![An item's history: the review failed the first build, the rework went to local-big](img/factory-item.png)

![The Diff tab](img/factory-diff.png)

![Stats per station, agent and harness](img/factory-stats.png)

While `relay serve` runs, it owns the line (`.relay/factory/lock`). `relay factory ... -server URL` sends commands to it, and `RELAY_TOKEN` supplies the token when one is set.

## Desktop app

relay ships as an app for macOS, Windows and Linux, built with [Wails](https://wails.io) in `desktop/`. Like the Claude and Slack desktop apps, it shows a web interface in a native window. It uses the system's own webview instead of bundling Chromium, so the app is about 20 MB: WebKit on macOS and Linux, WebView2 on Windows.

- **Start page:** open a repository with a native folder picker, or pick a recent one. Folders that have no `relay.json`, or one without a factory line, are offered the starter config.
- **The panel:** each repository's line runs in the app, on a random loopback port with a fresh token, and the window shows its panel. Opening another folder stops the current line. Work in progress is cut short and runs again next time, without counting as an error.
- **Native menus:** File › Open Folder (⌘O or Ctrl+O), File › Start Page (⇧⌘H or Ctrl+Shift+H), File › Reload, Edit, and Window.
- **One copy at a time:** launching it again brings the window forward, and a folder given on the command line opens there.
- **Remembers and logs:** recent folders are kept in the user config folder (`relay/desktop.json`), and the line's log in the user cache folder (`relay/desktop.log`).

Each release has `relay-<version>-macos-universal.dmg`, `relay-<version>-windows-amd64-setup.exe` (plus a portable zip) and `relay-<version>-linux-amd64-desktop.tar.gz`. The release workflow builds each on its own system. The apps are not code-signed yet:
- **macOS:** asks you to confirm the first launch. Right-click the app and choose Open.
- **Windows:** SmartScreen shows "Windows protected your PC". Choose More info, then Run anyway.

Signing needs an Apple Developer account, and optionally a Windows certificate.

To build it yourself:

```sh
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.4
cd desktop
wails build                      # macOS (Xcode command-line tools) and Windows
wails build -tags webkit2_41     # Linux: apt install libgtk-3-dev libwebkit2gtk-4.1-dev
```

The app lives in its own Go module, so the command-line build never needs cgo. It shares `internal/panel` with `relay serve`, and `internal/panel/panel_test.go` covers what the app relies on. CI builds it on Linux on every push.

### relay desktop


`relay desktop`, a build of the command with a window, opens the panel for the repository you run it in. It starts its own server on a random loopback port, with a fresh token, and a system webview opens it. The webview is WebKit on macOS and Linux, and WebView2 on Windows. The window needs cgo, so it is a separate build:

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

- **Binding.** The panel binds to loopback by default. Any other address gets a generated token unless you set one. Every `/api` call must carry it as a Bearer header. The UI keeps the token in `sessionStorage` and sends it as a header, never as a cookie, so another site cannot make calls on your behalf. Without a token the panel answers only to `localhost` names and refuses writes sent from another site's page (`TestPanelRefusesOtherSites`).
- **Page.** The page has a strict CSP (`script-src 'self'`, no inline scripts or styles, `frame-ancestors 'none'`). All item text is inserted as text, never as HTML.
- **Secrets.** API keys stay in the environment, and the panel shows only the variable's name. Header values are never sent to the panel. An edit that sends the placeholder back keeps the stored value (`TestConfigEditsValidateBeforeWriting`).
- **Inputs.** Item artifacts are read by plain file name only, and names that try to leave the item's folder are refused.
- **Files.** The explorer serves a repository file only if `git ls-files --cached --others --exclude-standard` lists it, so ignored files such as `.env` are never listed or served. The path must still be inside the checkout after symlinks are followed, files over 512 KB are cut, and binary files are flagged and not sent. `.relay/` is left out of the repository root; the vault has its own (`TestExplorerServesOnlyWhatGitShows`).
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
  - retries and fallbacks on agent stations (`TestAgentStationRetriesTransientErrors`, `TestAgentStationFallsBack`, `TestFallbackCycleStops`)
  - missing verdicts (`TestMissingVerdictIsNotAPass`)
  - gates as feedback (`TestGateFailureIsFeedback`)
  - human rejection (`TestHumanRejectReworks`)
  - WIP limits (`TestWIPLimit`)
  - cancellation (`TestCancelStopsARunningStage`)
  - crash recovery and the lock (`TestStoreRecoversAndLocks`)
  - the real pipeline as a station (`TestRealRelayStage`)
- `internal/factory/graph_test.go` covers panels under each quorum (`TestPanelQuorum`), a panelist that errors, lessons from one item reaching the next item's build, how points are pulled from a review (`TestLessonPoints`), the vault's shape and links, and the blueprint graph and lint (`TestBlueprintGraph`).
- `internal/server/server_test.go` drives the API: tokens, the item lifecycle, config edits that must validate before they write, the event stream, the hardware plan, console runs on their own branch (`TestConsoleRunsOnItsOwnBranch`), item diffs and live activity (`TestItemDiffAndActivity`), the explorer's file rules, and the line and notes graphs (`TestVaultAndLineGraph`). `internal/server/search_test.go` covers search by words, tags and path, with ignored files and symlinks out of the repository never read (`TestSearchAndTags`), and line clipping that keeps whole runes.
- `internal/notes/notes_test.go` covers frontmatter, tags, wikilinks and Markdown links (skipping code), and Obsidian's link resolution (`TestResolve`).
- `internal/models/models_test.go` covers hardware detection, backend and model choice, and config merging that keeps unknown keys and never overwrites an agent by accident.
- The panel itself was checked in a real browser (Playwright, Chromium) against the demo. Every page, the item drawer's four tabs, a console run, the Files reading view on vault and repository notes, search, tags, bookmarks, hover previews, embeds, hidden sidebars kept across a reload, all three graphs and the command palette were captured, and the browser logged no errors or Content Security Policy violations.

## Known limitations

- One process owns a line. There is no multi-user login: a token is one shared operator.
- WIP limits are per station, not per GPU. `max_concurrency` on each agent is what protects a model server.
- No benchmark has measured whether a cascade of open-weight models beats one strong model on cost per resolved item. `relay eval` measures single runs; the factory's Stats tab records the numbers a benchmark would need.
- The catalog's memory figures are planning guides from the sources in [MODELS.md](MODELS.md), not measurements on your hardware.
