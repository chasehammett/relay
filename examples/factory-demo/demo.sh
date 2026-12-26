#!/bin/sh
# The software factory end to end with a scripted open model (no GPU, no
# keys): every station runs through relay's own harness, so the panel shows
# live tool calls, repaired calls, gate checks and a rework.
#   sh examples/factory-demo/demo.sh        then open http://127.0.0.1:7070
set -e
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
relay=${RELAY:-relay}
work=$(mktemp -d)
(cd "$repo" && go run ./examples/fakemodel -addr 127.0.0.1:11999 -delay "${DEMO_DELAY:-900ms}") &
model=$!
trap 'kill $model 2>/dev/null' EXIT INT TERM
printf 'starting the demo model'
for _ in $(seq 1 120); do
  curl -s -o /dev/null -X POST http://127.0.0.1:11999/v1/chat/completions -d '{}' 2>/dev/null && break
  printf '.'; sleep 0.5
done
echo
cd "$work"
git init -q -b main
printf '# demo app\n\nTODO: everything\n' > README.md
git add . && git -c user.name=demo -c user.email=demo@example.com commit -q -m init
cp "$here/relay-open.json" relay.json
"$relay" factory add -d "Print a friendly greeting on start." "Add a greeting"
"$relay" factory add -d "Let users export their data as CSV." "CSV export"
"$relay" factory add -d "Stop the redirect loop after login." "Fix login redirect loop"
echo "repository: $work"
"$relay" serve ${SERVE_FLAGS:--open}
