package main

// relay agent: one agent, in your checkout, from the terminal. With an open
// model on vLLM or Ollama it is a local coding agent driven by relay's own
// harness; with any other agent it runs that agent the same way.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/gates"
	"github.com/chasehammett/relay/internal/redact"
	"github.com/chasehammett/relay/internal/workspace"
)

func cmdAgent(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "directory to work in (edited in place)")
	name := fs.String("agent", "", "agent from the config (default roles.worker)")
	check := fs.String("check", "", "command that must pass before the agent finishes (default: the config's gates; \"none\" to skip)")
	shell := fs.Bool("shell", false, "let the agent run shell commands (allow_shell) for this session")
	quiet := fs.Bool("q", false, "print only the agent's answer")
	_ = fs.Parse(args)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if *name == "" {
		*name = cfg.Roles.Worker
	}
	spec, ok := cfg.Agents[*name]
	if !ok {
		return fmt.Errorf("no agent named %q in %s", *name, *cfgPath)
	}
	if *shell {
		spec.AllowShell = true
	}
	a, err := config.Build(ctx, *name, spec)
	if err != nil {
		return err
	}
	root, err := workspace.Root(ctx, *dir)
	if err != nil {
		root = *dir
	}
	s := &agentSession{a: a, dir: root, out: os.Stdout, log: os.Stderr, quiet: *quiet, check: checkFor(*check, cfg.Gates)}
	if !*quiet {
		h := agent.HarnessOf(a)
		if h == "" {
			h = "cli"
		}
		fmt.Fprintf(os.Stderr, "relay agent: %s (harness %s) in %s\n", *name, h, root)
	}
	if task := strings.TrimSpace(strings.Join(fs.Args(), " ")); task != "" {
		return s.do(ctx, task)
	}
	return s.repl(ctx, os.Stdin)
}

// checkFor turns the -check flag into a Request.Check: a command, the
// config's gates on what changed, or nothing.
func checkFor(flagValue string, gs []config.Gate) func(string) func(context.Context) (string, bool) {
	switch {
	case flagValue == "none":
		return nil
	case flagValue != "":
		gs = []config.Gate{{Name: "check", Run: flagValue}}
	case len(gs) == 0:
		return nil
	}
	return func(dir string) func(context.Context) (string, bool) {
		return func(ctx context.Context) (string, bool) {
			changed, err := workspace.Changed(ctx, dir)
			if err != nil {
				changed = nil // not a git checkout: run the gates in full
			}
			res, ok := gates.RunScoped(ctx, dir, gs, changed)
			return redact.String(gates.Report(res)), ok
		}
	}
}

type agentSession struct {
	a       agent.Agent
	dir     string
	out     io.Writer
	log     io.Writer
	quiet   bool
	check   func(string) func(context.Context) (string, bool)
	history []string // one line per finished task, carried into the next
	cost    float64
}

func (s *agentSession) do(ctx context.Context, task string) error {
	prompt := task
	if len(s.history) > 0 {
		prompt = "Earlier in this session you finished these tasks in this checkout:\n- " +
			strings.Join(s.history, "\n- ") + "\n\nNow: " + task
	}
	req := agent.Request{Role: "agent", Prompt: prompt, Dir: s.dir}
	if s.check != nil {
		req.Check = s.check(s.dir)
	}
	if !s.quiet {
		req.Trace = s.trace
	}
	res, err := s.a.Run(ctx, req)
	s.cost += res.CostUSD
	if err != nil {
		return err
	}
	fmt.Fprintln(s.out, strings.TrimSpace(res.Output))
	if !s.quiet {
		fmt.Fprintln(s.log, s.summary(res))
	}
	s.history = append(s.history, task+" -> "+firstN(strings.ReplaceAll(strings.TrimSpace(res.Output), "\n", " "), 200))
	return nil
}

func (s *agentSession) trace(e agent.HarnessEvent) {
	mark := "  ->"
	if e.Err {
		mark = "  !!"
	}
	switch e.Kind {
	case "turn":
		return
	case "tool":
		fmt.Fprintf(s.log, "%s %s %s\n", mark, e.Tool, e.Detail)
	default:
		fmt.Fprintf(s.log, "%s [%s] %s\n", mark, e.Kind, e.Detail)
	}
}

func (s *agentSession) summary(res agent.Result) string {
	line := fmt.Sprintf("  (%s, %d in / %d out tokens, $%.4f", res.Duration.Round(1e8), res.InputTokens, res.OutputTokens, res.CostUSD)
	if h := res.Harness; h != nil {
		line += fmt.Sprintf("; %d turns, %d tool calls, %d edits", h.Turns, h.ToolCalls, h.Edits)
		if h.Repaired > 0 {
			line += fmt.Sprintf(", %d repaired", h.Repaired)
		}
		if h.Compactions > 0 {
			line += fmt.Sprintf(", %d compactions", h.Compactions)
		}
		if h.Checks > 0 {
			line += fmt.Sprintf(", checks %d run / %d failed", h.Checks, h.ChecksFailed)
		}
	}
	return line + ")"
}

// repl reads one task per line until EOF or "exit".
func (s *agentSession) repl(ctx context.Context, in io.Reader) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	fmt.Fprintln(s.log, "type a task and press Enter; exit or Ctrl-D to quit")
	for {
		fmt.Fprint(s.log, "> ")
		if !sc.Scan() {
			fmt.Fprintln(s.log)
			break
		}
		task := strings.TrimSpace(sc.Text())
		if task == "" {
			continue
		}
		if task == "exit" || task == "quit" {
			break
		}
		if err := s.do(ctx, task); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			fmt.Fprintln(s.log, "error:", err)
		}
	}
	if s.cost > 0 {
		fmt.Fprintf(s.log, "session cost $%.4f\n", s.cost)
	}
	return sc.Err()
}
