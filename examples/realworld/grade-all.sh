#!/bin/sh
# grade-all.sh REPO: grades every shipped item of a real-world run on the
# hidden tests, one project per item.
here=$(cd "$(dirname "$0")" && pwd)
repo=${1:?usage: grade-all.sh REPO}
total=0 passed=0
for f in "$repo"/.relay/factory/items/*/item.json; do
  [ -f "$f" ] || continue
  line=$(python3 -c "import json,sys; d=json.load(open(sys.argv[1])); print(d['status'], d.get('branch',''), d['title'].replace(' ','_'))" "$f")
  set -- $line
  status=$1 branch=$2 title=$(echo "$3" | tr _ ' ')
  total=$((total + 1))
  if [ "$status" != done ] || [ -z "$branch" ]; then
    echo "NOT SHIPPED  $title ($status)"
    continue
  fi
  proj=$(git -C "$repo" diff --name-only "$(git -C "$repo" merge-base main "$branch")" "$branch" | cut -d/ -f1 | grep -E '^(py|js|rust|go|java)$' | sort -u | head -1)
  res=$("$here/grade.sh" "$repo" "$branch" | grep -E "^(PASS|FAIL) $proj\b")
  case $res in
    PASS*) echo "PASS hidden  $title ($proj)"; passed=$((passed + 1)) ;;
    *) echo "FAIL hidden  $title: $res" ;;
  esac
done
echo "$passed/$total items shipped and pass the hidden tests"
