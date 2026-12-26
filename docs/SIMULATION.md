# Multi-agent simulation

`examples/sim` runs the software factory through 20 scenarios with many agents at once, end to end, through the real `relay` binary. Each scenario:

1. starts a fresh git repository
2. writes a `relay.json` whose agents point at scripted model personas
3. queues work items and drives `relay factory add`, `run -until-idle` and `approve`
4. checks what happened, using two sources: each item's record under `.relay/factory`, and the personas' own counters

```sh
make sim                                   # builds bin/relay, runs all 20
go run ./examples/sim -relay bin/relay -only quorum -v   # some, with relay's output
```

CI runs it after the factory demo. It needs no GPU, keys or network, and takes about a minute.

## The personas

One local server hosts every persona at `/p/<name>/v1`. Each persona answers both the OpenAI chat API and the Anthropic Messages API, so the same model can be put behind either adapter. Each one plans, explores, writes a feature note, reviews and gives verdicts the way a coding model would. Each has a temperament:

| trait | values |
| --- | --- |
| tool calls | `native`, or written as text: `hermes` (`<tool_call>`), `qwen` (`<function=…>`), `fenced` (a JSON code block); or `broken` (trailing comma, arguments double-encoded), `alias` (`create_file`, `file_path`, `cat`, …) |
| faults | 500 on every Nth request, 429 with `Retry-After` on every Mth, or dead (every request 503) |
| reviews | `pass`, `strict-once` (fails the first look), `always-fail`, `no-verdict`, `late` (leaves the verdict off until asked) |
| other | a delay per reply; `big` (reads a 300 KB file and greps it, to fill an 8K window) |

A persona counts several things:

- requests, split by wire format
- injected errors
- the most calls it had in flight at once
- tool calls it wrote as text, and how many relay ran
- requests that carried relay's compaction marks
- every verdict it gave

When an item comes back for rework, a persona changes its file, as a model acting on review feedback would.

## Results

The latest run had all 20 scenarios passing every check:

| scenario | items | time | requests | over Anthropic API | injected errors | text tool calls run | checks |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `mixed-wire` | done 4 | 2.2s | 96 | 32 | 0 | 16/16 | 7/7 |
| `tools-hermes-openai` | done 2 | 0.5s | 12 | 0 | 0 | 6/6 | 3/3 |
| `tools-qwen-openai` | done 2 | 0.5s | 12 | 0 | 0 | 6/6 | 3/3 |
| `tools-fenced-openai` | done 2 | 0.5s | 12 | 0 | 0 | 6/6 | 3/3 |
| `tools-broken-openai` | done 2 | 0.5s | 12 | 0 | 0 | | 2/2 |
| `tools-alias-openai` | done 2 | 0.5s | 12 | 0 | 0 | | 2/2 |
| `tools-alias-anthropic` | done 2 | 0.4s | 12 | 8 | 0 | | 2/2 |
| `tools-hermes-anthropic` | done 2 | 0.5s | 12 | 8 | 0 | 6/6 | 3/3 |
| `flaky-provider` | done 3 | 17.1s | 58 | 0 | 27 | | 3/3 |
| `dead-with-fallback` | done 2 | 0.9s | 32 | 0 | 12 | | 3/3 |
| `quorum-all` | done 2 | 1.1s | 48 | 8 | 0 | | 3/3 |
| `quorum-majority` | done 2 | 1.0s | 48 | 8 | 0 | | 3/3 |
| `quorum-any` | done 2 | 0.5s | 24 | 4 | 0 | | 3/3 |
| `no-verdict-reviewer` | failed 1 | 15.4s | 18 | 0 | 0 | | 2/2 |
| `late-verdict-openai` | done 2 | 0.5s | 18 | 0 | 0 | | 3/3 |
| `late-verdict-anthropic` | done 2 | 0.5s | 18 | 6 | 0 | | 3/3 |
| `andon` | failed 2, queued 3 | 1.4s | 30 | 0 | 0 | | 3/3 |
| `load` | done 16 | 3.3s | 160 | 0 | 0 | 48/48 | 6/6 |
| `compaction-openai` | done 1 | 0.3s | 8 | 0 | 0 | | 2/2 |
| `compaction-anthropic` | done 1 | 0.3s | 8 | 6 | 0 | | 2/2 |

What each scenario checks:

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
- Times are on a two-core machine. Delays come from backoffs, not the personas.
