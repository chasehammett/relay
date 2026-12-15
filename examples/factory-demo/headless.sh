#!/bin/sh
# The factory demo without the panel, for CI: two items through all eight
# stations, approving at each human station, then checks that both shipped
# and that the review's rejection sent each one back to build once.
set -e
here=$(cd "$(dirname "$0")" && pwd)
relay=${RELAY:-relay}
work=$(mktemp -d)
cd "$work"
git init -q -b main && git -c user.name=demo -c user.email=demo@example.com commit -q --allow-empty -m init
cp "$here/relay.json" "$here/station.sh" .
export DEMO_STATE="$work" DEMO_DELAY=0
"$relay" factory add -d "Print a friendly greeting on start." "Add a greeting"
"$relay" factory add -d "Let users export their data as CSV." "CSV export"
for _ in 1 2 3; do
  "$relay" factory run -until-idle >/dev/null 2>&1
  for id in $("$relay" factory ls | awk '$2 == "waiting" {print $1}'); do
    "$relay" factory approve "$id" >/dev/null
  done
done
"$relay" factory ls
test "$("$relay" factory ls | awk '$2 == "done"' | wc -l)" -eq 2
for id in $("$relay" factory ls | awk 'NR > 1 {print $1}'); do
  "$relay" factory show "$id" | grep -q "build          visit 2  local-big"
done
echo "factory demo: both items shipped, each reworked once by local-big"
