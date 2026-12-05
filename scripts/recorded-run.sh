#!/usr/bin/env bash
# One real-model run that shows failure handling, kept as evidence.
#
#   scripts/recorded-run.sh /path/to/repo "goal" [relay.json]
#
# It needs real agents (relay doctor must pass). What it does:
#   1. Makes the worker's first choice a model ID that does not exist, so
#      every call to it fails with a validation error and relay falls back
#      to the real worker.
#   2. Records every agent call (-record), so the run replays offline later.
#   3. Kills relay with SIGKILL as soon as the first task merges, then
#      resumes it, which must not redo the merged task.
#   4. Writes the HTML timeline and copies the run's files to
#      docs/runs/<run-id>/ in this repository.
set -euo pipefail
repo=$(cd "$1" && pwd); goal=$2; cfg=${3:-$repo/relay.json}
here=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
python3 - "$cfg" "$work/relay.json" <<'PY'
import json, sys
c = json.load(open(sys.argv[1]))
worker = c["roles"]["worker"]
spec = dict(c["agents"][worker])
if spec.get("type") == "cli":
    spec["command"] = ["sh", "-c", "echo 'simulated outage' >&2; exit 75"]
else:
    spec["model_id"] = "relay-recorded-run-model-that-does-not-exist"
c["agents"]["broken-" + worker] = spec
c["roles"]["worker"] = "broken-" + worker
c.setdefault("resilience", {}).setdefault("fallbacks", {})["broken-" + worker] = worker
c.setdefault("routing", {}).pop("pool", None)
json.dump(c, open(sys.argv[2], "w"), indent=2)
PY
relay doctor -c "$work/relay.json" -C "$repo"
relay run -c "$work/relay.json" -C "$repo" -record "$work/calls.jsonl" "$goal" > "$work/run.log" 2>&1 &
pid=$!
id=""
while kill -0 "$pid" 2>/dev/null; do
  id=$(sed -n 's/^relay run \([0-9]*-[0-9]*-[0-9a-f]*\) from.*/\1/p' "$work/run.log" | head -1)
  if [ -n "$id" ] && grep -q '"to":"merged"' "$repo/.relay/runs/$id/events.jsonl" 2>/dev/null; then
    kill -9 "$pid"; echo "killed relay (SIGKILL) after the first merge"; break
  fi
  sleep 1
done
wait "$pid" || true
test -n "$id" || { cat "$work/run.log"; exit 1; }
relay resume -C "$repo" "$id" || true
relay view -C "$repo" "$id"
mkdir -p "$here/docs/runs/$id"
cp "$repo/.relay/runs/$id"/{report.json,events.jsonl,ledger.jsonl,trace.jsonl,report.html} "$work/calls.jsonl" "$work/relay.json" "$here/docs/runs/$id/"
echo "evidence in docs/runs/$id (open report.html); replay offline with:"
echo "  relay run -c docs/runs/$id/relay.json -C <fresh clone at the same base> -replay docs/runs/$id/calls.jsonl \"$goal\""
