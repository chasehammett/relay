// The starter config written by relay init.

package config

// Sample is written by `relay init`.
const Sample = `{
  "agents": {
    "claude": {
      "type": "cli",
      "command": ["claude", "-p", "--permission-mode", "acceptEdits", "{prompt}"],
      "timeout_minutes": 30
    },
    "ergo": {
      "type": "bedrock",
      "model_id": "PASTE_ERGO_MODEL_OR_INFERENCE_PROFILE_ID_FROM_BEDROCK_CONSOLE",
      "region": "us-east-1",
      "price_in_per_mtok": 1.0,
      "price_out_per_mtok": 3.0,
      "max_turns": 60,
      "allow_shell": true
    },
    "codex": {
      "type": "cli",
      "command": ["codex", "exec", "--full-auto", "{prompt}"],
      "timeout_minutes": 30
    }
  },
  "roles": {
    "planner": "claude",
    "worker": "ergo",
    "escalation": "claude",
    "verifier": "claude"
  },
  "gates": [
    { "name": "build", "run": "go build ./..." },
    { "name": "test",  "run": "go test ./..." }
  ],
  "max_attempts": 3,
  "escalation_attempts": 1,
  "parallel": 3,
  "max_rounds": 2,
  "budget_usd": 10,
  "resilience": {
    "call_retries": 2,
    "backoff_seconds": 2,
    "breaker_threshold": 3,
    "fallbacks": { "ergo": "claude" }
  }
}
`
