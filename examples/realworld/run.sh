#!/bin/sh
# run.sh CONFIG [-headless]: puts the five-language pack in front of a line.
#
#   sh examples/realworld/run.sh claude-line        # Claude Code CLI, live panel
#   sh examples/realworld/run.sh claude-sonnet      # one model on every role
#   sh examples/realworld/run.sh anthropic-api      # needs ANTHROPIC_API_KEY
#   sh examples/realworld/run.sh oracle -headless   # no model: checks the plumbing
#
# It makes a fresh git repository from testdata/repo, writes the config as
# relay.json, queues one item per project and runs the line: with the live
# panel by default, or to the end with -headless. Then it grades every
# shipped branch on the hidden tests.
set -e
here=$(cd "$(dirname "$0")" && pwd)
cfg=${1:?usage: run.sh CONFIG [-headless]}
relay=${RELAY:-relay}
[ -f "$here/configs/$cfg.json" ] || { echo "no config $cfg; have: $(ls "$here/configs" | sed 's/.json//' | tr '\n' ' ')"; exit 2; }
repo=${REPO:-$(mktemp -d "${TMPDIR:-/tmp}/relay-realworld-$cfg-XXXX")}
cp -r "$here/testdata/repo/." "$repo/"
sed "s#\"ORACLE\"#\"$here/oracle.sh\"#" "$here/configs/$cfg.json" > "$repo/relay.json"
cd "$repo"
git init -q -b main && git add -A && git -c user.name=realworld -c user.email=realworld@example.com commit -q -m "acme-services"
add() { "$relay" factory add -d "$2" "$1" >/dev/null; }
add "Fix the token bucket rate limiter" "py/ratelimit.py: TokenBucket must refill continuously (fractions of a second count), never hold more than capacity tokens, allow a request when it has at least cost tokens, and consume nothing when it rejects one. Keep the API. Make py/test_ratelimit.py pass and add tests for what you fix. Run ./check.sh before you finish."
add "Compound durations in parseDuration" "js/duration.js: parseDuration must accept one or more <number><unit> parts with units ms, s, m, h and d (\"1h30m\", \"2m30s500ms\", \"1d 2h\"), decimal numbers (\"1.5h\"), and spaces between parts. Anything else, an empty string included, must throw a RangeError. Make js/duration.test.js pass. Run ./check.sh before you finish."
add "SemVer 2.0 precedence for prereleases" "rust/src/lib.rs: compare must follow SemVer 2.0 precedence (section 11 of semver.org): a prerelease ranks below its release; prerelease identifiers compare left to right, numeric ones as numbers, alphanumeric ones in ASCII order, numeric below alphanumeric, and a shorter set below a longer one it prefixes. Build metadata is ignored. Invalid versions, empty prerelease identifiers included, are errors. Make the tests in rust/tests pass. Run ./check.sh before you finish."
add "Make the cache safe for concurrent use" "go/cache.go: Cache is shared by many goroutines. Make it safe for concurrent use (go test -race must pass), treat an entry as expired once the clock reaches its deadline, drop expired entries on Get, and add Len() returning the number of entries that have not expired. Run ./check.sh before you finish."
add "Fix the interval merger" "java/src/IntervalMerger.java: merge must accept intervals in any order, merge overlapping and touching ones ([1,3] and [3,5] become [1,5]), return them sorted by start, and never modify its input. Make java/test/MergeTest.java pass. Run ./check.sh before you finish."
echo "repository: $repo"
if [ "$2" = -headless ]; then
  "$relay" factory run -until-idle
else
  echo "open the panel and watch; press Ctrl-C when the line is idle, then grade with:"
  echo "  sh $here/grade-all.sh $repo"
  "$relay" serve ${SERVE_FLAGS:--open}
fi
sh "$here/grade-all.sh" "$repo"
