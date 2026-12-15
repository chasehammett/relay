#!/bin/sh
# Stand-in for every model in the factory demo, so the whole line runs with
# no GPU and no API key. The prompt arrives as $1; the agent name as $2.
# The reviewer fails each item's first build once, so you can watch a rework
# go back to build and escalate to the next model in the cascade.
p="$1"
title=$(printf '%s\n' "$p" | sed -n 's/^Title: //p' | head -1)
slug=$(printf '%s' "$title" | tr 'A-Z ' 'a-z-' | tr -cd 'a-z0-9-')
sleep "${DEMO_DELAY:-2}"
case "$p" in
  *"You are the PLANNER"*)
    printf '{"summary":"one task","tasks":[{"id":"impl","title":"implement it","instructions":"write the feature file","acceptance":"file exists","difficulty":"easy"}]}\n' ;;
  *"You are a WORKER"*)
    goal_title=$(printf '%s\n' "$p" | sed -n '/OVERALL GOAL/{n;p;}' | head -1)
    f=$(printf '%s' "$goal_title" | tr 'A-Z ' 'a-z-' | tr -cd 'a-z0-9-').md
    { echo "# $goal_title"; echo; echo "Implemented by $2."; } >> "features-$f"
    echo "wrote features-$f" ;;
  *"You are the VERIFIER"*)
    printf '{"pass": true, "summary": "the feature file is present", "issues": []}\n' ;;
  *"You are the plan-review station"*|*"You are the qa station"*)
    printf '## %s\n\nChecked against the spec. No blocking problems.\n\nVERDICT: PASS\n' "$title" ;;
  *"You are the review station"*)
    mark="${DEMO_STATE:-/tmp}/reviewed-$slug"
    if [ ! -f "$mark" ]; then
      touch "$mark"
      printf '## Review of %s\n\n1. The empty-input case from the spec is not handled.\n2. No test covers the error path.\n\nVERDICT: FAIL\n' "$title"
    else
      printf '## Review of %s\n\nEvery acceptance criterion is met; the error path now has a test.\n\nVERDICT: PASS\n' "$title"
    fi ;;
  *"You are the spec station"*)
    printf '## Spec: %s\n\n### Acceptance criteria\n1. The feature works for valid input.\n2. Empty input returns a clear error.\n\n### Holdout scenarios\n- Unicode input\n- Very long input\n' "$title" ;;
  *)
    printf '## Brief: %s\n\nProblem: users asked for it. Smallest useful version: one command. Out of scope: settings.\n' "$title" ;;
esac
