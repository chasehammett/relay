#!/bin/sh
# Stand-in worker that knows how to fix this demo repo's three tasks.
# A real run puts Ergo, Claude Code or Codex here. The prompt arrives as $1.
case "$1" in
  *Clamp*) sed -i.bak 's|return lo // bug: should be hi|return hi|' calc.go && rm -f calc.go.bak ;;
  *"add Max"*) grep -q 'func Max' calc.go || printf '\nfunc Max(a, b int) int {\n\tif a > b {\n\t\treturn a\n\t}\n\treturn b\n}\n' >> calc.go ;;
  *"add Abs"*) grep -q 'func Abs' calc.go || printf '\nfunc Abs(x int) int {\n\tif x < 0 {\n\t\treturn -x\n\t}\n\treturn x\n}\n' >> calc.go ;;
  *) echo "worker: no idea how to do this" >&2; exit 1 ;;
esac
echo "implemented"
