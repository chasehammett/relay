# Multi-agent simulation

`examples/sim` runs the software factory through 22 scenarios with many agents at once, end to end, through the real `relay` binary. Each scenario:

1. starts a fresh git repository holding a small Go module with a test
2. writes a `relay.json` whose agents point at scripted model personas
3. queues work items and drives `relay factory add`, `run -until-idle` and `approve`
4. checks what happened, using two sources: each item's record under `.relay/factory`, and the personas' own counters
5. checks every shipped item again without trusting relay: it checks out the item's branch, confirms the branch adds a test file, and runs `go test` on it

The work is real code. Workers write a Go function and its test. The gates run `go vet` and `go test` in three places:

- inside the worker's call, before it may finish
- after each attempt, before it merges
- at the `qa` station

```sh
make sim                                   # builds bin/relay, runs all 22
go run ./examples/sim -relay bin/relay -only quorum -v   # some, with relay's output
```

CI runs it after the factory demo. It needs no GPU, keys or network, only Go, and takes about two minutes.

## The personas

One local server hosts every persona at `/p/<name>/v1`. Each persona answers both the OpenAI chat API and the Anthropic Messages API, so the same model can be put behind either adapter. Each one plans, explores, writes a Go function and its test, reviews and gives verdicts the way a coding model would. Each has a temperament:

| trait | values |
| --- | --- |
| tool calls | `native`, or written as text: `hermes` (`<tool_call>`), `qwen` (`<function=…>`), `fenced` (a JSON code block); or `broken` (trailing comma, arguments double-encoded), `alias` (`create_file`, `file_path`, `cat`, …) |
| faults | 500 on every Nth request, 429 with `Retry-After` on every Mth, or dead (every request 503) |
| reviews | `pass`, `strict-once` (fails the first look), `always-fail`, `no-verdict`, `late` (leaves the verdict off until asked) |
| code | correct; `buggy` (the first draft fails its own test, fixed once relay shows the failure); `liar` (never fixes it, and calls the test flaky) |
| other | a delay per reply; `big` (reads a 300 KB file and greps it, to fill an 8K window) |

A persona counts several things:

- requests, split by wire format
- injected errors
- the most calls it had in flight at once
- tool calls it wrote as text, and how many relay ran
- requests that carried relay's compaction marks
- every verdict it gave
- Go files and test files it wrote
- test failures relay showed it mid-call, and the fixes it made

When an item comes back for rework, a persona changes its file, as a model acting on review feedback would.

## Results

The latest run had all 22 scenarios passing every check. The last column comes from the driver's own checkout of each shipped branch, not from relay. In total, 43 branches were checked and 86 tests passed.

| scenario | items | time | requests | over Anthropic API | injected errors | `go test` on shipped branches | checks |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `tdd-buggy-worker` | done 3 | 5.8s | 33 | 12 | 0 | 6 tests passing | 4/4 |
| `tests-block-bad-code` | failed 1 | 5.9s | 45 | 0 | 0 | nothing shipped | 3/3 |
| `mixed-wire` | done 4 | 8.5s | 104 | 32 | 0 | 8 tests passing | 8/8 |
| `tools-hermes-openai` | done 2 | 2s | 14 | 0 | 0 | 4 tests passing | 4/4 |
| `tools-qwen-openai` | done 2 | 2s | 14 | 0 | 0 | 4 tests passing | 4/4 |
| `tools-fenced-openai` | done 2 | 2s | 14 | 0 | 0 | 4 tests passing | 4/4 |
| `tools-broken-openai` | done 2 | 2s | 14 | 0 | 0 | 4 tests passing | 3/3 |
| `tools-alias-openai` | done 2 | 2s | 14 | 0 | 0 | 4 tests passing | 3/3 |
| `tools-alias-anthropic` | done 2 | 2s | 14 | 10 | 0 | 4 tests passing | 3/3 |
| `tools-hermes-anthropic` | done 2 | 2s | 14 | 10 | 0 | 4 tests passing | 4/4 |
| `flaky-provider` | done 3 | 21.6s | 68 | 0 | 31 | 6 tests passing | 4/4 |
| `dead-with-fallback` | done 2 | 2.4s | 34 | 0 | 12 | 4 tests passing | 4/4 |
| `quorum-all` | done 2 | 3.3s | 52 | 8 | 0 | 4 tests passing | 4/4 |
| `quorum-majority` | done 2 | 3.3s | 52 | 8 | 0 | 4 tests passing | 4/4 |
| `quorum-any` | done 2 | 1.7s | 26 | 4 | 0 | 4 tests passing | 4/4 |
| `no-verdict-reviewer` | failed 1 | 16.3s | 19 | 0 | 0 | nothing shipped | 2/2 |
| `late-verdict-openai` | done 2 | 1.7s | 20 | 0 | 0 | 4 tests passing | 4/4 |
| `late-verdict-anthropic` | done 2 | 1.7s | 20 | 6 | 0 | 4 tests passing | 4/4 |
| `andon` | failed 2, queued 3 | 1.8s | 35 | 0 | 0 | nothing shipped | 3/3 |
| `load` | done 16 | 14.7s | 176 | 0 | 0 | 32 tests passing | 7/7 |
| `compaction-openai` | done 1 | 1.6s | 9 | 0 | 0 | 2 tests passing | 3/3 |
| `compaction-anthropic` | done 1 | 1.7s | 9 | 7 | 0 | 2 tests passing | 3/3 |

Each passing branch runs two tests: the module's own, and the one the worker wrote.

What each scenario checks:

- **tdd-buggy-worker**: the worker's first draft returns `add_a_greeting` where its test expects `add-a-greeting`.
  - Relay runs `go test` inside the call, before the worker may finish, and sends it the failure.
  - The worker fixes the code in the same call, so every item ships on its first build visit with no rework.
  - The worker saw 3 failures and made 3 fixes.
- **tests-block-bad-code**: the worker's code never passes its test, and it answers the failure by calling the test flaky. Relay showed it the failing tests 12 times across its attempts. The item failed at build and never reached review or `qa`.
- **mixed-wire**: three providers on one line. A Qwen-style local model writes its tool calls as text, GPT is behind the OpenAI API, and Claude is behind the Anthropic API.
  - Claude plans and sits on a review panel with GPT (quorum `all`). Claude fails each item's first review.
  - Every item is reviewed twice and rebuilt once.
  - The build cascade gives each rebuild to GPT.
  - Claude's requests all arrive over the Messages API.
  - Every text tool call is repaired and run.
- **tools-\***: every sloppy tool-call style, on both wires. Each item ships on its first build.
- **flaky-provider**: about half of all requests fail (500 on every 3rd, 429 on every 5th). Every item still ships. Retries absorb at least 9 in 10 of the injected errors before they reach a station.
- **dead-with-fallback**: the configured agent is down, and `resilience.fallbacks` names a healthy one. Every station, agent and build alike, falls back, and the record names the agent that did the work.
- **quorum-\***: a panel of one lenient and two strict reviewers. `all` and `majority` send each item back once; `any` passes it first time.
- **no-verdict-reviewer** and **late-verdict-\***: a review with no verdict never ships an item. A reviewer that forgets the line and gives it when asked ships in one visit.
- **andon**: a gate that always fails, with `stop_after_failures` 2. The line stops after two failed items. WIP is per station, so a third item was already building while the second sat at the gate. It finishes that build and waits; the last two never start.
- **load**: 16 items at WIP 6, each worker capped at 2 calls in flight. Every item ships, each built once. Neither worker ever goes over its cap, and both reach it.
- **compaction-\***: an 8K window and a 300 KB file. Relay compacts the conversation, the worker carries on from its notes, and the item ships.

## What the simulation found

The first run failed checks in 10 of 18 scenarios. Five of those failures were relay's fault, and all five are fixed. The rest were simulator mistakes: a persona that wrote the same bytes on rework, a counting error, and two checks that were too strict.

1. **Agent stations ignored `resilience`.** The build pipeline retried, fell back and ran a breaker. Agent stations did none of that, so one dead endpoint failed every item at a spec or review station, even with a healthy fallback configured.
   - Before: `dead-with-fallback` shipped 0/2; the fallback served 0 requests.
   - Now: agent stations retry transient errors with backoff and `Retry-After`, follow the fallback chain, and keep the cost of failed attempts. The visit records who answered.
   - Tests: `TestAgentStationRetriesTransientErrors`, `TestAgentStationFallsBack`, `TestFallbackCycleStops`.
2. **One bad turn threw away the whole conversation.** A 429 on turn 5 failed the call, and the retry started the task from turn 1.
   - Before: `flaky-provider` shipped 0/3, with 10 station visits ending in error.
   - Now: the harness retries a transient turn in place, with the same conversation (`TestTransientTurnErrorsRetryInPlace`).
   - The first turn is not retried in place. With it retried, the dead-endpoint fallback took 28.8 s; without, 0.9 s.
3. **Rate limits tripped the circuit breaker.** A provider that sent three 429s in a row was taken out of the run. A 429 means the endpoint is alive; the breaker is for dead ones. Rate limits no longer count toward it (`TestRateLimitsDoNotTripBreaker`).
4. **A forgotten verdict cost a full rerun.** A review without its `VERDICT:` line was a station error. The whole review ran again after 5 s, then after 10 s.
   - Now the reviewer is asked for the line in the same conversation (`Request.Require`, `TestRequireAsksAgainInTheSameCall`).
   - `late-verdict` ships in one visit.
5. **Failure reasons were cut off.** Task failures were logged as `all attempts failed; last failure:` with nothing after the colon. The events and the panel showed only that line. A headline that ends in a colon now takes the next line with it (`TestFirstLineKeepsTheReason`).

## Limits

- Personas are scripted. They test relay's handling of what models do: formats, faults, verdicts, load. They don't test whether a real model writes good code. For that, run `relay eval` per model and harness.
- Each scenario runs the line through the CLI with `run -until-idle`. The andon holds only within one run: a later `factory run` starts the line again, as an operator restart would.
- Times are on a two-core machine. Most of the time goes to `go test` and to backoffs, not the personas.
