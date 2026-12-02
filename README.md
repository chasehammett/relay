# relay

A planner, worker and verifier pipeline for AI coding agents. Use any mix of agents. Correctness is decided by your tests.

A strong model plans the work and reviews it. A cheap model does the bulk of the implementation in parallel, isolated git worktrees. Your own build and test commands decide what passes. Failures are retried with the error output, then escalated to a stronger agent. Everything lands on one branch for you to review, and your checkout is never touched.

```
goal ─► Planner ─► tasks + deps ─► Workers (parallel worktrees)
                                    │  gates fail → retry with output
                                    │  still failing → escalate
                                    ▼
                        merged on relay/<run>/integration
                                    │
                         gates + Verifier ─► pass, or fix tasks → next round
```

## Why

Cheap coding models such as Amazon Ergo ($1/$3 per million tokens) are good enough for well-scoped tasks but weaker on first attempts and long tasks. Frontier models plan and review better but cost far more. relay puts each model where it is strong, uses deterministic gates as the referee, and keeps a per-call cost ledger, so you can measure the trade-off on your own code instead of guessing.

## Features

- **Agent-agnostic.** One interface, two adapters. **CLI** wraps any headless agent: Claude Code, Codex, OpenCode, Aider. **Bedrock** runs any Converse model (Ergo, Claude, Nova, Kimi) with a built-in, path-confined tool loop.
- **Gates decide, models advise.** A task passes only when your commands (`go test ./...`, `npm test`, lint) exit 0.
- **Isolation.** One git worktree per task, merged `--no-ff` into an integration branch. A dirty tree is refused, and `.relay/` stays out of `git status`.
- **Dependency-aware parallelism.** Tasks run in topological waves, and each wave sees all earlier work.
- **Retry ladder.** The worker gets N attempts with failure feedback, then the escalation agent takes over.
- **Conflict handling.** A conflicting parallel task is redone once on the new tip instead of being hand-resolved by a model.
- **Verification rounds.** Verifier findings become sequential fix tasks, bounded by `max_rounds`.
- **Cost ledger and budget.** JSONL record of every call, a per-agent summary, and a hard `budget_usd` stop.
- **Clean commits.** Your git identity is the author, plus one `Agent:` line saying which agent did the task.

## Try it in 10 seconds (no API keys)

```sh
./examples/script-agents/demo.sh
```

Shell scripts stand in for the agents. The worker's first attempt is deliberately wrong, so you can watch the gate reject it and the retry land:

```
[hello] attempt 1 with worker (worker)
[hello] gates failed (check)
[hello] attempt 2 with worker (worker)
[hello] merged
...
run 20261202-090522-dadab7: passed=true gates=true rounds=1
tasks:
  r1 hello        merged     attempts=2 agent=worker
  r1 test         merged     attempts=1 agent=worker
review:  git diff ef1c4b39ab5b..relay/20261202-090522-dadab7/integration
merge:   git merge relay/20261202-090522-dadab7/integration
```

## Use it for real

```sh
go install github.com/chasehammett/relay/cmd/relay@latest
cd your-repo
relay init                 # writes relay.json
# set the Ergo model_id from the Bedrock console, adjust gates for your stack
relay plan "add rate limiting to the /login handler"    # see the plan only
relay run  "add rate limiting to the /login handler"
```

The default `relay.json` uses Claude Code to plan, verify and handle escalations, and Ergo on Bedrock as the worker:

```json
{
  "agents": {
    "claude": { "type": "cli", "command": ["claude", "-p", "--permission-mode", "acceptEdits", "{prompt}"] },
    "ergo":   { "type": "bedrock", "model_id": "<from Bedrock console>", "region": "us-east-1",
                "price_in_per_mtok": 1.0, "price_out_per_mtok": 3.0, "allow_shell": true }
  },
  "roles": { "planner": "claude", "worker": "ergo", "escalation": "claude", "verifier": "claude" },
  "gates": [ { "name": "build", "run": "go build ./..." }, { "name": "test", "run": "go test ./..." } ],
  "max_attempts": 3, "escalation_attempts": 1, "parallel": 3, "max_rounds": 2, "budget_usd": 10
}
```

To swap an agent, change `roles`. To add one, add an entry under `agents`. `{prompt}` must be its own argv element; it is passed as a single argument and never through a shell. Set `"stdin": true` for agents that read the prompt from stdin.

Bedrock uses the standard AWS credential chain (`AWS_PROFILE`, SSO, env vars), and you can also set `profile` per agent. Each run writes `report.json` and `ledger.jsonl` under `.relay/runs/<run-id>/`.

## Configuration reference

| key | default | meaning |
|---|---|---|
| `agents.<name>.type` | | `cli` or `bedrock` |
| `command`, `stdin`, `env`, `timeout_minutes` | | CLI agent settings |
| `model_id`, `region`, `profile`, `max_turns`, `max_tokens`, `allow_shell`, `price_*_per_mtok` | | Bedrock agent settings |
| `roles.planner/worker/verifier` | required | which agent fills each role |
| `roles.escalation` | none | stronger agent after the worker gives up |
| `gates[]` | none | `{name, run, timeout_minutes}` shell commands; all must exit 0 |
| `max_attempts` | 3 | worker attempts per task |
| `escalation_attempts` | 1 if escalation set | escalation attempts per task |
| `parallel` | 3 | concurrent workers per wave |
| `max_rounds` | 2 | verify → fix cycles |
| `budget_usd` | none | stop when metered spend reaches this |

## Project layout

```
cmd/relay/            CLI entry point and binary end-to-end test
internal/agent/       Agent interface, CLI adapter, Bedrock tool-loop adapter
internal/config/      relay.json schema and validation
internal/workspace/   git worktrees, commits, merges
internal/gates/       build/test/lint runner
internal/pipeline/    planner, wave scheduler, retry ladder, verifier rounds
internal/ledger/      per-call cost and outcome ledger
docs/DESIGN.md        decisions, alternatives, trade-offs
examples/             keyless demo with script agents
```

## Testing

```sh
make check     # gofmt, go vet, go test -race -cover
```

Pipeline tests run against real git repositories, with fake agents covering retries, escalation, dependency ordering, forced merge conflicts, verifier-driven rounds, budget stops, and malformed model output. A binary end-to-end test builds `relay` and drives it with script agents. The Bedrock tool loop is tested against a scripted model, including path-escape attempts. See [docs/DESIGN.md](docs/DESIGN.md#testing-strategy).

## Limitations

See [docs/DESIGN.md](docs/DESIGN.md#known-limitations-and-next-steps). The short version: gates run in full on every attempt, interrupted runs can't be resumed yet, and CLI agent cost isn't metered.

## License

MIT
