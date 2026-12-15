#!/bin/sh
# The software factory end to end with stand-in models: no GPU, no keys.
#   sh examples/factory-demo/demo.sh        then open http://127.0.0.1:7070
set -e
here=$(cd "$(dirname "$0")" && pwd)
relay=${RELAY:-relay}
work=$(mktemp -d)
cd "$work"
git init -q -b main && git -c user.name=demo -c user.email=demo@example.com commit -q --allow-empty -m init
cp "$here/relay.json" "$here/station.sh" .
export DEMO_STATE="$work"
"$relay" factory add -d "Print a friendly greeting on start." "Add a greeting"
"$relay" factory add -d "Let users export their data as CSV." "CSV export"
echo "repository: $work"
exec "$relay" serve -open
