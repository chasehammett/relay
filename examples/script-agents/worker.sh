#!/bin/sh
# Stand-in worker: the prompt arrives as $1. The first attempt at "hello"
# is deliberately wrong so you can watch the gate reject it and the retry land.
case "$1" in
  *"TASK hello:"*"ATTEMPT"*) printf 'echo hello\n' > hello.sh ;;
  *"TASK hello:"*)           printf 'echo helo\n'  > hello.sh ;;
  *"TASK test:"*)            printf '[ "$(sh hello.sh)" = hello ]\n' > test.sh ;;
  *) echo "unknown task" >&2; exit 1 ;;
esac
echo "implemented"
