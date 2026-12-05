#!/usr/bin/env bash
# Does orchestration beat a single agent? Real models, real cost.
#
#   scripts/benchmark.sh relay.json repo1 [repo2 ...]
#
# Mines tasks from commits after SINCE (default 2026-07-01, after the models'
# training cutoffs), then grades relay, each feature switched off, and each
# role's agent working alone, on the same hidden tests. Start with MAX=5 per
# repository and read the cost line before scaling up.
set -euo pipefail
cfg=$1; shift
since=${SINCE:-2026-07-01}; max=${MAX:-5}
out=${OUT:-bench-$(date +%Y%m%d)}; mkdir -p "$out"
: > "$out/tasks.jsonl"
for r in "$@"; do
  relay mine -repo "$r" -since "$since" -max "$max" -out "$out/tasks-$(basename "$r").jsonl"
  cat "$out/tasks-$(basename "$r").jsonl" >> "$out/tasks.jsonl"
done
relay eval -tasks "$out/tasks.jsonl" -ablate "$cfg" -out "$out/results.jsonl"
relay report -results "$out/results.jsonl" -out "$out/report.md"
relay tune -results "$out/results.jsonl" > /dev/null 2> "$out/routing-advice.txt" || true
echo "report: $out/report.md   routing advice: $out/routing-advice.txt"
