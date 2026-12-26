package main

// relay factory workflows and ci: ready-made stations and the CI file.

import (
	"context"
	"fmt"
	"os"
	"slices"
	"text/tabwriter"

	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/workflows"
)

// workflowCommand lists the ready-made stations for this repository, or
// prints and writes its CI file.
func workflowCommand(ctx context.Context, f *factory.Foreman, a factoryArgs) error {
	if a.sub == "workflows" {
		cfg, _ := f.Config()
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "WORKFLOW\tON THE LINE\tCOMMAND")
		for _, w := range workflows.List(f.Repo, cfg.Factory) {
			run, on := w.Stage.Run, "no"
			if w.On {
				on = "yes"
			} else if w.Missing != "" {
				run = w.Missing
			} else if run == "" {
				run = "push, open the change, wait for CI"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", w.ID, on, run)
		}
		return tw.Flush()
	}
	host := forge.GitHub
	if c, err := forge.Open(ctx, f.Repo, ""); err == nil {
		host = c.Kind
	}
	text, err := workflows.CIFile(workflows.Detect(f.Repo), host, slices.Contains(a.pos, "self-hosted"))
	if err != nil {
		return err
	}
	if !slices.Contains(a.pos, "write") {
		fmt.Print(text)
		return nil
	}
	path, err := workflows.WriteCI(f.Repo, host, text)
	if err == nil {
		fmt.Printf("wrote %s; commit it so new items start from it\n", path)
	}
	return err
}
