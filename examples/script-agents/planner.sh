#!/bin/sh
# Stand-in planner: always proposes the same two-task plan.
cat <<'JSON'
{"summary":"greeting script with a test","tasks":[
 {"id":"hello","title":"Add hello.sh","instructions":"create hello.sh that prints hello","acceptance":"sh hello.sh prints hello"},
 {"id":"test","title":"Add test.sh","instructions":"create test.sh asserting hello.sh output","acceptance":"sh test.sh exits 0","depends_on":["hello"]}
]}
JSON
