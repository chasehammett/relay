#!/bin/sh
# Stand-in verifier: passes when every gate on the merged result passed.
case "$1" in
  *": FAIL"*) echo '{"pass":false,"summary":"a gate failed","issues":[{"title":"fix the failing gate","instructions":"make go build and go vet pass"}]}' ;;
  *) echo '{"pass":true,"summary":"gates pass and the change matches the goal","issues":[]}' ;;
esac
