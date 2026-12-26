#!/bin/sh
# oracle.sh PROMPT: a stand-in agent for checking the pipeline, not a model.
# It answers the planner and verifier, approves reviews, and as a worker
# copies the reference solution for the project its task names.
here=$(cd "$(dirname "$0")" && pwd)
p=$1
sleep "${ORACLE_DELAY:-0}"  # to make a live run watchable
case $p in
  *"You are the PLANNER"*)
    echo '{"summary":"apply the fix","tasks":[{"id":"fix","title":"fix the project","instructions":"apply the fix the goal describes","acceptance":"./check.sh passes","difficulty":"easy"}]}' ;;
  *"You are the VERIFIER"*)
    echo '{"pass": true, "summary": "the change matches the goal and the tests pass", "issues": []}' ;;
  *"station"*)
    printf 'The change does what the item asks and has tests.\n\nVERDICT: PASS\n' ;;
  *)
    for proj in py js rust go java; do
      case $p in *"$proj/"*)
        cp -r "$here/testdata/solutions/$proj/." "./$proj/"
        echo "Applied the reference fix to $proj/."
        exit 0 ;;
      esac
    done
    echo "no project named in the task" >&2; exit 1 ;;
esac
