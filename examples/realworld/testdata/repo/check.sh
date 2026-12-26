#!/bin/sh
# Runs the test suite of every project that differs from main (committed or
# not), or of all of them with "all". A tree identical to main passes.
set -e
cd "$(dirname "$0")"
if [ "$1" = all ]; then
  changed="py/ js/ rust/ go/ java/"
else
  base=$(git merge-base HEAD main 2>/dev/null || echo main)
  changed=$( (git diff --name-only "$base"; git ls-files --others --exclude-standard) | sort -u)
fi
ran=0
for p in py js rust go java; do
  echo "$changed" | grep -q "^$p/" || continue
  ran=1
  echo "== $p"
  case $p in
    py)   (cd py && python3 -m pytest -q -p no:cacheprovider) ;;
    js)   (cd js && node --test) ;;
    rust) (cd rust && cargo test -q --offline) ;;
    go)   (cd go && go test -race -count=1 ./...) ;;
    java) (cd java && ./test.sh) ;;
  esac
done
[ $ran = 1 ] || echo "no project changed"
