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
	"path/filepath"
	"strings"
	"syscall"
)

const usage = `relay: planner -> workers -> verifier for coding agents

Run the pipeline:
  relay init   [-c relay.json] [-factory]                 write a starter config (with a factory blueprint)
  relay plan   [-c relay.json] [-C dir] "goal"            print the plan only
  relay run    [-c relay.json] [-C dir] "goal"            plan, implement, verify
               [-record calls.jsonl] [-replay calls.jsonl]  save every agent call, or replay a saved run offline
  relay resume [-c relay.json] [-C dir] <run-id>          continue an interrupted run
  relay doctor [-c relay.json] [-C dir]                   check agents, credentials and gates first
  relay view   [-C dir] [-open] <run-id>                  the run as an HTML timeline
  relay pr     [-C dir] [-base main] <run-id>             push the result and open a pull or merge request
  relay mcp    [-C dir] [-c relay.json]                   serve relay_plan, relay_run, relay_status over MCP (stdio)

One agent in your checkout:
  relay agent [-agent name] [-check cmd] [-shell] ["task"]  relay's harness on an open model (or any agent); no task: a prompt

Run it as a software factory:
  relay setup  [-backend vllm|ollama] [-write]            pick open-weight models for this machine and wire them in
  relay serve  [-c relay.json] [-addr 127.0.0.1:7070]     run the line with the web control panel
  relay desktop [-c relay.json]                           the same panel in its own window
  relay factory add|ls|show|approve|reject|run ...        work items from the terminal

Describe it:
  relay spec   [-c relay.json]                            export as an Oracle Agent Spec flow

Measure it:
  relay mine   -repo dir -since 2026-06-01 -out tasks.jsonl
  relay eval   -tasks tasks.jsonl -ablate relay.json -chaos relay.json
  relay report -results results.jsonl
  relay export -results results.jsonl -solver relay      (SWE-bench predictions)
  relay skills [-pack pstack] [name]                     the skill library; a name prints that skill
  relay tune   -results results.jsonl -c relay.json -o tuned.json   routing advice from solo baselines

relay never touches your checked-out branch. Run results land on
relay/<run-id>/integration; review and merge it yourself.
`

func main() {
	// relay-desktop started with no arguments (a double-click) opens the panel.
	if len(os.Args) < 2 && strings.HasPrefix(filepath.Base(os.Args[0]), "relay-desktop") {
		os.Args = append(os.Args, "desktop")
	}
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := dispatch(ctx, os.Args[1], os.Args[2:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "relay:", err)
		os.Exit(1)
	}
}

// commands maps each subcommand to its implementation.
var commands = map[string]func(ctx context.Context, args []string) error{
	"init":    func(_ context.Context, a []string) error { return cmdInit(a) },
	"plan":    func(ctx context.Context, a []string) error { return cmdRun(ctx, "plan", a) },
	"run":     func(ctx context.Context, a []string) error { return cmdRun(ctx, "run", a) },
	"resume":  cmdResume,
	"doctor":  cmdDoctor,
	"view":    cmdView,
	"pr":      cmdPR,
	"mcp":     cmdMCP,
	"spec":    func(_ context.Context, a []string) error { return cmdSpec(a) },
	"mine":    cmdMine,
	"eval":    cmdEval,
	"report":  func(_ context.Context, a []string) error { return cmdReport(a) },
	"export":  func(_ context.Context, a []string) error { return cmdExport(a) },
	"skills":  func(_ context.Context, a []string) error { return cmdSkills(a) },
	"tune":    func(_ context.Context, a []string) error { return cmdTune(a) },
	"setup":   cmdSetup,
	"serve":   cmdServe,
	"factory": cmdFactory,
	"agent":   cmdAgent,
	"desktop": cmdDesktop,
}

func dispatch(ctx context.Context, name string, args []string) error {
	switch name {
	case "version", "-v", "--version":
		return cmdVersion()
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	}
	cmd, ok := commands[name]
	if !ok {
		return fmt.Errorf("unknown command %q\n\n%s", name, usage)
	}
	return cmd(ctx, args)
}
