// Command relay runs a planner -> workers -> verifier pipeline over any mix of
// coding agents, and measures it against hidden tests mined from git history.
//
// Each subcommand lives in its own file: cmd_init.go, cmd_run.go (plan, run),
// cmd_spec.go, cmd_mine.go, cmd_eval.go (eval, report, export).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

const usage = `relay: planner -> workers -> verifier for coding agents

Run the pipeline:
  relay init   [-c relay.json]                            write a starter config
  relay plan   [-c relay.json] [-C dir] "goal"            print the plan only
  relay run    [-c relay.json] [-C dir] "goal"            plan, implement, verify

Describe it:
  relay spec   [-c relay.json]                            export as an Oracle Agent Spec flow

Measure it:
  relay mine   -repo dir -since 2026-06-01 -out tasks.jsonl
  relay eval   -tasks tasks.jsonl -ablate relay.json -chaos relay.json
  relay report -results results.jsonl
  relay export -results results.jsonl -solver relay      (SWE-bench predictions)

relay never touches your checked-out branch. Run results land on
relay/<run-id>/integration; review and merge it yourself.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "init":
		err = cmdInit(args)
	case "plan", "run":
		err = cmdRun(ctx, os.Args[1], args)
	case "mine":
		err = cmdMine(ctx, args)
	case "eval":
		err = cmdEval(ctx, args)
	case "spec":
		err = cmdSpec(args)
	case "report":
		err = cmdReport(args)
	case "export":
		err = cmdExport(args)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		err = fmt.Errorf("unknown command %q\n\n%s", os.Args[1], usage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
}
