#!/bin/sh
# relay's measurement side, end to end, with no API keys:
#   1. build a small Go repository with real history
#   2. relay mine:  turn its commits into tasks with hidden tests
#   3. relay eval:  run the harness oracles, relay, and every chaos scenario
#   4. print the report
# Usage, from the repository root: ./examples/eval-demo/demo.sh
set -e
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
HERE="$ROOT/examples/eval-demo"
go build -o "$ROOT/bin/relay" "$ROOT/cmd/relay"
WORK=$(mktemp -d)
REPO="$WORK/calc"
mkdir -p "$REPO"
cd "$REPO"
git init -q -b main
git config user.name "Maintainer"
git config user.email "maintainer@example.com"
commit() { git add -A && git commit -q -m "$1"; }

printf 'module example.com/calc\n\ngo 1.21\n' > go.mod
cat > calc.go <<'GO'
package calc

func Add(a, b int) int { return a + b }

// Clamp limits v to [lo, hi].
func Clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return lo // bug: should be hi
	}
	return v
}
GO
cat > calc_test.go <<'GO'
package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("add")
	}
}

func TestClamp(t *testing.T) {
	if Clamp(-1, 0, 10) != 0 || Clamp(5, 0, 10) != 5 {
		t.Fatal("clamp")
	}
}
GO
commit "initial calc package"

printf '\nfunc Max(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\treturn b\n}\n' >> calc.go
printf '\nfunc TestMax(t *testing.T) {\n\tif Max(2, 7) != 7 || Max(7, 2) != 7 {\n\t\tt.Fatal("max")\n\t}\n}\n' >> calc_test.go
commit "feat: add Max returning the larger of two ints"

sed -i.bak 's|return lo // bug: should be hi|return hi|' calc.go && rm -f calc.go.bak
sed -i.bak 's|Clamp(5, 0, 10) != 5 {|Clamp(5, 0, 10) != 5 \|\| Clamp(99, 0, 10) != 10 {|' calc_test.go && rm -f calc_test.go.bak
commit "fix: Clamp returns lo for values above hi"

printf '\nfunc Abs(x int) int {\n\tif x < 0 {\n\t\treturn -x\n\t}\n\treturn x\n}\n' >> calc.go
printf '\nfunc TestAbs(t *testing.T) {\n\tif Abs(-4) != 4 || Abs(3) != 3 {\n\t\tt.Fatal("abs")\n\t}\n}\n' >> calc_test.go
commit "feat: add Abs for ints"

cd "$HERE"
echo "== relay mine"
"$ROOT/bin/relay" mine -repo "$REPO" -since 2000-01-01 -out "$WORK/tasks.jsonl"
echo
echo "== relay eval (oracles + relay + chaos)"
"$ROOT/bin/relay" eval -tasks "$WORK/tasks.jsonl" -chaos relay.json -out "$WORK/results.jsonl" > "$WORK/report.md"
cat "$WORK/report.md"
echo
echo "files: $WORK (tasks.jsonl, results.jsonl, results.trace.jsonl, report.md)"
