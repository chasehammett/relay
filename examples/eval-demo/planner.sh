#!/bin/sh
# Stand-in planner: one task per goal. The worker reads the goal itself.
echo '{"summary":"single task","tasks":[{"id":"t1","title":"implement the goal","instructions":"Implement the goal described above.","acceptance":"go build and go vet pass"}]}'
