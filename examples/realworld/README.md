# Real-world pack: five languages, hidden tests

A polyglot monorepo with one real bug or missing feature per project:

| project | language | task |
| --- | --- | --- |
| `py/ratelimit.py` | Python, pytest | token bucket refills by whole seconds, overfills, and rejects a request it can afford |
| `js/duration.js` | JavaScript, node:test | `parseDuration` takes one unit; needs compound parts, decimals, days, spaces, and a `RangeError` on anything else |
| `rust/src/lib.rs` | Rust, cargo test | `compare` ignores prereleases; needs full SemVer 2.0 precedence and errors for bad versions |
| `go/cache.go` | Go, go test -race | an unlocked map shared by goroutines; needs locking, exact expiry, eviction on read and `Len()` |
| `java/src/IntervalMerger.java` | Java, javac | assumes sorted input, splits touching intervals and changes its input |

Each project ships tests the agents can see and run (`./check.sh` runs the suites of the projects that differ from `main`). Grading adds hidden tests and puts back the original visible ones, so an agent that edits or deletes tests gains nothing. That is the same method `relay eval` uses.

```sh
make build
sh examples/realworld/validate.sh                          # the pack is fair: start 0/5, reference 5/5
RELAY=$PWD/bin/relay sh examples/realworld/run.sh claude-line     # live panel, Claude Code CLI
RELAY=$PWD/bin/relay sh examples/realworld/run.sh oracle -headless  # no model: checks the plumbing
```

## Configs

| config | what runs |
| --- | --- |
| `claude-line` | Haiku builds first; Sonnet, then Opus take rebuilds; Opus reviews. Sonnet plans and verifies. Claude Code CLI, using its sign-in. |
| `claude-haiku`, `claude-sonnet`, `claude-opus` | one model on every role, to compare them on the same five tasks |
| `anthropic-api` | the `claude-line` shape over the Anthropic API through relay's own harness; needs `ANTHROPIC_API_KEY` |
| `oracle` | not a model: applies the reference solutions, to check the line, the five toolchains and the grading |

Every Claude config runs `claude -p` with edits allowed and only `./check.sh` as a shell command. Each run makes its own throwaway repository.

`run.sh` opens the panel; when the line is idle, stop it and every shipped branch is graded:

```
PASS hidden  Fix the token bucket rate limiter (py)
...
5/5 items shipped and pass the hidden tests
```

`grade.sh REPO REF` grades any branch or commit; `grade-all.sh REPO` grades a whole run.

## Results

The oracle line ships all five items, and every branch passes the hidden tests; CI runs it with `validate.sh` on every push. That checks relay, the toolchains and the grading, not a model.

Model results go here once a run is made with a signed-in Claude. In the session that built this pack, the Claude Code CLI was not signed in and no API key was set, so no model has run it yet.
