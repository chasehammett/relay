#!/bin/sh
# grade.sh REPO REF: grades one branch (or commit) of a real-world run on the
# hidden tests. The project's original tests are restored first, so an agent
# that edited or deleted them gains nothing. Prints one line per project.
set -e
here=$(cd "$(dirname "$0")" && pwd)
repo=$1 ref=${2:-HEAD}
[ -n "$repo" ] || { echo "usage: grade.sh REPO [REF]"; exit 2; }
dir=$(mktemp -d)
trap 'git -C "$repo" worktree remove --force "$dir" >/dev/null 2>&1; rm -rf "$dir"' EXIT
git -C "$repo" worktree add -f --detach "$dir" "$ref" >/dev/null 2>&1
t=$here/testdata/repo
cp "$t/py/test_ratelimit.py" "$dir/py/"; cp "$here/testdata/hidden/py/"*.py "$dir/py/"
cp "$t/js/duration.test.js" "$dir/js/"; cp "$here/testdata/hidden/js/"*.js "$dir/js/"
mkdir -p "$dir/rust/tests"; cp "$t/rust/tests/"*.rs "$here/testdata/hidden/rust/tests/"*.rs "$dir/rust/tests/"
cp "$t/go/cache_test.go" "$here/testdata/hidden/go/"*.go "$dir/go/"
mkdir -p "$dir/java/test"; cp "$t/java/test/"*.java "$here/testdata/hidden/java/test/"*.java "$dir/java/test/"; cp "$t/java/test.sh" "$dir/java/"
pass=0
for p in py js rust go java; do
  case $p in
    py)   cmd="python3 -m pytest -q -p no:cacheprovider" ;;
    js)   cmd="node --test" ;;
    rust) cmd="cargo test -q --offline" ;;
    go)   cmd="go test -race -count=1 ./..." ;;
    java) cmd="./test.sh" ;;
  esac
  if (cd "$dir/$p" && sh -c "$cmd") >"$dir/.grade-$p.log" 2>&1; then
    echo "PASS $p"; pass=$((pass + 1))
  else
    echo "FAIL $p: $(grep -m1 -E 'FAILED|panicked|AssertionError|Error|FAIL|failureType' "$dir/.grade-$p.log" | cut -c1-140)"
  fi
done
echo "$pass/5 projects pass the visible and hidden tests"
