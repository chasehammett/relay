# The harness

A harness is the loop that turns a model into a coding agent. It sends the task and the tools, runs each tool call the model makes, returns the results, and repeats until the model says it is done. Claude Code and Codex are harnesses. relay has its own, in `internal/agent/`. Every `openai` agent (OpenAI-compatible servers, including vLLM and Ollama), every `anthropic` agent (the Messages API) and every `bedrock` agent runs through it. Each adapter only translates one model turn to its API: `turn` in `openai.go`, `anthropic.go` and `bedrock_tools.go`. The loop is `run` in `harness.go`, and it is the same for every provider.

It is built for open-weight models, which make mistakes a frontier model rarely makes. Eight such mistakes are scripted in `TestHarnessScenarios`, played by a fake OpenAI-compatible server:

| Scenario | relay 0.1 harness (commit 64eaefc) | This harness |
| --- | --- | --- |
| Clean tool calls | pass | pass |
| Tool call written as `<tool_call>` text | fail | pass |
| Tool call written as Qwen3-Coder XML | fail | pass |
| Another harness's edit tool (`str_replace`, `old_str`) | fail | pass |
| Arguments with a trailing comma | fail | pass |
| A targeted edit instead of a full rewrite | fail | pass |
| Reply cut off at the output token limit | fail | pass |
| Long task against a server's context limit | fail (HTTP 400) | pass |
| **Total** | **1 of 8** | **8 of 8** |

The old column comes from running the same test file against commit 64eaefc: copy `internal/agent/harness_scenarios_test.go` into a checkout of that commit and run `go test -run TestHarnessScenarios -v ./internal/agent/`. The scenarios use only what the OpenAI adapter has always had, so they compile against both versions. These are scripted failure modes, not a benchmark with real models. They show that each failure is now handled. They don't show how often real models hit each one. Measuring that needs real models: `relay eval` with one solver per harness on the same tasks.

## What it does

**Tools** (`tools.go`, `search.go`). `list_files`, `find_files` (globs with `**`), `grep` (RE2, with a path and glob filter, at most 200 matches), and `read_file` with `offset` and `limit` for long files. `edit_file` replaces exact text that must be unique, or every match with `replace_all`. When nothing matches exactly but one block matches apart from trailing whitespace or line endings, it uses that block. `write_file` creates files, and `run_command` exists only with `allow_shell`. All of them are confined to the checkout, through symlinks too.

**Repair** (`repair.go`). When a server's tool parser misses the model's format, the call arrives as text. The harness recognizes four forms and runs the call:
- Hermes and Qwen `<tool_call>{...}</tool_call>`
- Qwen3-Coder `<function=name><parameter=key>...</parameter></function>`
- fenced JSON
- a reply that is only a JSON call

Only calls to real tools count, so ordinary JSON in an answer is left alone. Broken arguments are repaired where possible:
- a code fence around the JSON
- text around the object
- trailing commas
- arguments sent as a JSON string

When repair fails, the model gets the tool's argument names back. Tool and argument names from other harnesses are mapped to relay's: `str_replace`, `bash`, `view`, `file_path`, `old_str`, `cmd`, and more. An unknown tool gets the list of real ones.

**Truncated replies.** A reply cut off by the output limit is not taken as the answer. The model is asked to continue in smaller steps.

**Context** (`context.go`). The harness tracks how full the window is, starting from the server's own prompt-token count. Near two thirds full it acts in two steps:
- It replaces old tool output and old file contents in write and edit calls with a short note. The newest four results stay whole, and every call stays paired with its result, so the conversation stays valid for every API.
- If the window is still too full, it asks the model for notes (done, learned, still to do, problems). It then continues from the task plus those notes. If the summary call fails, it keeps the task and the newest exchanges that fit.

No single tool result may take more than a quarter of the window. Set `context_tokens` to the server's real window. `relay setup` does this: it starts vLLM with `--max-model-len` and Ollama with `OLLAMA_CONTEXT_LENGTH`, because Ollama defaults to a 4K context below 24 GiB of VRAM and silently cuts longer prompts.

**Checks inside the loop.** A worker's request carries the run's gates as `Request.Check` (`gateCheck` in `internal/pipeline/workers.go`). When the model says it is done and it changed files, the harness runs the gates. A failure goes back to the model with the gate output, up to `max_checks` times (default 2). Most broken attempts are then fixed inside one call instead of costing a whole new attempt. The gates still run after the call and decide on their own, so the check helps but never passes anything. Planner and verifier calls get no check.

**Transient errors mid-task.** A 429, a 5xx or a dropped connection on any turn after the first is retried in place, up to three times, waiting 1, 2 then 4 seconds or as long as the server's `Retry-After` asks (at most 30). The conversation so far is resent as it was, so the task does not start over. The first turn is not retried here: there is nothing to keep, and a dead endpoint should reach the resilience layer's retries and fallback quickly. Retries are traced and counted.

**Required answers.** A caller can set `Request.Require` to read the final answer. If it returns a follow-up, the harness sends it in the same conversation, at most twice. Verdict stations use it: a review that forgets its `VERDICT:` line is asked for one instead of failing the visit and rerunning the whole review.

**Stats.** Every call reports `HarnessStats`: turns, tool calls, tool errors, repairs, truncations, compactions, edits, check runs, in-place retries and required follow-ups. `relay agent` prints them.

## Other harnesses on the same model

An `openai` agent can run its model under another harness. The model server stays the same, and only the loop changes:

```json
"qwen-relay":  { "type": "openai", "base_url": "http://gpu:8000/v1", "model_id": "qwen3-coder-30b" },
"qwen-claude": { "type": "openai", "base_url": "http://gpu:8000/v1", "model_id": "qwen3-coder-30b", "harness": "claude-code" },
"qwen-codex":  { "type": "openai", "base_url": "http://gpu:8000/v1", "model_id": "qwen3-coder-30b", "harness": "codex" }
```

- **`claude-code`** runs `claude -p --model <model_id>` with `ANTHROPIC_BASE_URL` set to the server (without `/v1`). Every Claude model alias is mapped to your model, so background calls do not ask for a model the server does not have. vLLM serves the Anthropic Messages API that Claude Code uses, and Ollama has since 0.14.0.
- **`codex`** runs `codex exec -m <model_id>` with a custom provider set entirely by `-c` overrides, so `~/.codex` is untouched. It points at the server's Responses API (`/v1/responses`). Ollama added that endpoint in 0.13.3. There are reports of tool calls failing through Ollama's Responses endpoint with local models, so prefer vLLM for this harness, or check it with `relay agent -agent qwen-codex` first.

Cost for both comes from the agent's own `price_*_per_mtok` (0 for a local server), not from the CLI's price table. Both commands are in `internal/config/harness.go`. They were checked against the installed CLIs: Claude Code 2.1.354 sent `POST /v1/messages` with the configured model and token to a logging server, and Codex 0.173.0 sent `POST /v1/responses` the same way. Neither was run against a real model here.

The factory records which harness worked each station visit, and the Stats tab compares models and harnesses side by side.

## relay agent

```sh
relay agent "add a --json flag to the list command"   # roles.worker, in this checkout
relay agent -agent local-big -shell                    # a prompt: one task per line
relay agent -check "go test ./..." "fix the flaky test"
```

`relay agent` runs one agent in your checkout and edits it in place, like Claude Code. It uses the config's gates as the in-loop check unless you pass `-check`, or `-check none` to skip it. As it works it prints each tool call, repair, compaction and check, then the answer and the stats:

```
relay agent: local (harness relay) in /home/you/repo
  -> [repair] 1 tool call(s) written as text
  -> grep func Hello
  -> edit_file greet.go
  !! [check] ### gate spelling: FAIL
  -> edit_file greet.go
  -> [check] ### gate spelling: PASS
  (0s, 500 in / 50 out tokens, $0.0000; 5 turns, 3 tool calls, 2 edits, 1 repaired, checks 2 run / 1 failed)
Hello now returns hello.
```

That output is from `TestAgentCommand`, which drives the built binary against a scripted model. The panel's **Console** page runs the same harness from the browser on its own branch and streams the same steps; see [FACTORY.md](FACTORY.md#the-control-panel).

## The Anthropic adapter

An `anthropic` agent calls `POST /v1/messages` with `x-api-key` and `anthropic-version: 2023-06-01`, so Claude can sit on any role or station with a key straight from Anthropic:

```json
"claude": { "type": "anthropic", "model_id": "claude-sonnet-5-5", "price_in_per_mtok": 3, "price_out_per_mtok": 15 }
```

- The key comes from `ANTHROPIC_API_KEY`, or the variable `api_key_env` names. It is never read from the file.
- `base_url` points it at any server that speaks the Messages API instead; a trailing `/v1` is fine. No key is required there unless `api_key_env` is set.
- `max_tokens` is required by the API and defaults to 8192 per reply. A reply cut off at it (`stop_reason: max_tokens`) is continued, like every adapter.
- Tool results go back as `tool_result` blocks inside user messages, and consecutive messages of one role are merged, because the API requires roles to alternate.
- HTTP errors are classified like the OpenAI adapter's: 429 and 529 (overloaded) are retried and honour `Retry-After`.

`TestAnthropicMessagesLoop` runs a read, a truncated reply and an edit against a fake Messages API and checks the headers, the alternation and the cost.

## Settings

| key | default | meaning |
| --- | --- | --- |
| `harness` | `relay` | `relay`, `claude-code` or `codex`; the last two need an `openai` agent with `base_url` |
| `context_tokens` | 32768 (`openai`), 200000 (`anthropic`), 128000 (`bedrock`) | the model's context window |
| `max_checks` | 2 | in-loop check runs per worker call; negative turns them off |
| `max_turns` | 60 | model turns per call |

## Testing

- `TestHarnessScenarios`: the eight scenarios above, over HTTP.
- `TestHarnessRecoversAndFinishes`: one loop through text calls, an unknown tool, broken JSON, an aliased edit and a truncated reply.
- `TestChecksRunBeforeFinishing`: a failing check is fixed inside the call, and no edits means no check.
- `TestCompactionKeepsALongTaskInsideTheWindow`: no turn is sent over the window, and the model's notes carry the task on.
- `TestConverseMessagesAlternate`: Bedrock's alternating roles survive tool results followed by check feedback.
- `TestEditFile`, `TestSearchTools`, `TestToolCallsFromText`, `TestParseArgsRepairs`: the tools and the repair rules.
- `TestWorkersCanRunTheGatesInsideTheirCall`: the pipeline hands workers, and only workers, the gates.
- `TestTransientTurnErrorsRetryInPlace` and `TestTurnRetriesSkipFirstTurnAndPermanentErrors`: a 429 and a 500 mid-task are retried with the same conversation; the first turn, a 400 and a fourth failure are not.
- `TestRequireAsksAgainInTheSameCall`: a missing verdict is asked for in the same call, at most twice.
- The multi-agent simulation (`docs/SIMULATION.md`) runs every tool-call style on both wire formats through the real binary.
- `TestExternalHarnessCommands`, `TestHarnessValidation`: the Claude Code and Codex commands and their checks.
- `TestAgentCommand`: `relay agent` end to end on the built binary.
