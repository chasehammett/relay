#!/bin/sh
# Stand-in verifier: passes when the merged result's gates passed.
case "$1" in
  *"gate check: FAIL"*) echo '{"pass":false,"summary":"checks fail","issues":[{"title":"fix hello","instructions":"make sh hello.sh print hello"}]}' ;;
  *) echo '{"pass":true,"summary":"hello.sh and its test are in place and passing","issues":[]}' ;;
esac
