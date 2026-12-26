#!/bin/sh
# validate.sh: proves the pack is fair. The starting code must fail every
# project's tests, and the reference solutions must pass all of them,
# hidden ones included.
set -e
here=$(cd "$(dirname "$0")" && pwd)
repo=$(mktemp -d)
trap 'rm -rf "$repo"' EXIT
cp -r "$here/testdata/repo/." "$repo/"
git -C "$repo" init -q -b main
git -C "$repo" add -A
git -C "$repo" -c user.name=pack -c user.email=pack@example.com commit -q -m start
echo "starting code (every project should fail):"
before=$("$here/grade.sh" "$repo" main); echo "$before" | sed 's/^/  /'
echo "$before" | grep -q '^0/5' || { echo "validate: some project already passes before any fix"; exit 1; }
git -C "$repo" checkout -q -b solved
cp -r "$here/testdata/solutions/." "$repo/"
git -C "$repo" add -A
git -C "$repo" -c user.name=pack -c user.email=pack@example.com commit -q -m solved
echo "reference solutions (every project should pass):"
after=$("$here/grade.sh" "$repo" solved); echo "$after" | sed 's/^/  /'
echo "$after" | grep -q '^5/5' || { echo "validate: a reference solution fails"; exit 1; }
echo "pack ok"
