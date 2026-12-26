package main

// relay factory issues, import, pr, workflows and ci: the line and the repository's host.
// relay skills: the skill library.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/skills"
	"github.com/chasehammett/relay/internal/workflows"
)

func forgeCommand(ctx context.Context, f *factory.Foreman, a factoryArgs) error {
	c, err := forge.Open(ctx, f.Repo, "")
	if err != nil {
		return err
	}
	if a.sub == "pr" {
		id, err := a.id()
		if err != nil {
			return err
		}
		link, err := forge.OpenItem(ctx, c, f, id)
		if err == nil {
			fmt.Println(link)
		}
		return err
	}
	issues, err := c.Issues(ctx, "")
	if err != nil {
		return err
	}
	if a.sub == "issues" {
		taken := forge.Taken(f)
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ISSUE\tTITLE\tLABELS\tON THE LINE")
		for _, is := range issues {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", forge.Ref(is.Number), is.Title, strings.Join(is.Labels, ", "), taken[is.URL])
		}
		return tw.Flush()
	}
	return importIssues(f, c, issues, a.pos)
}

// importIssues queues the open issues whose numbers are named.
func importIssues(f *factory.Foreman, c *forge.Client, issues []forge.Issue, names []string) error {
	if len(names) == 0 {
		return errors.New("usage: relay factory import <number> [<number>]")
	}
	byNumber := map[int]forge.Issue{}
	for _, is := range issues {
		byNumber[is.Number] = is
	}
	var pick []forge.Issue
	for _, p := range names {
		n, err := strconv.Atoi(strings.TrimPrefix(p, "#"))
		if err != nil {
			return fmt.Errorf("%q is not an issue number", p)
		}
		is, ok := byNumber[n]
		if !ok {
			return fmt.Errorf("issue %d is not open on %s", n, c.Project)
		}
		pick = append(pick, is)
	}
	items, err := forge.Import(f, pick)
	for _, it := range items {
		fmt.Printf("queued %s at %s\n", it.ID, it.Stage)
	}
	if err == nil && len(items) < len(pick) {
		fmt.Printf("%d already on the line\n", len(pick)-len(items))
	}
	return err
}

func cmdSkills(args []string) error {
	fs := flag.NewFlagSet("skills", flag.ExitOnError)
	dir := fs.String("C", ".", "repository")
	pack := fs.String("pack", "", "only this pack: gstack, pstack, astack, mstack, icm, project, home")
	_ = fs.Parse(args)
	list := skills.List(skills.Roots("", *dir))
	if want := fs.Arg(0); want != "" {
		for _, s := range list {
			if s.Name == want || s.Ref() == want {
				fmt.Println(s.Text())
				return nil
			}
		}
		return fmt.Errorf("no skill named %q", want)
	}
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SKILL\tFOR\tLOOK FIRST")
	for _, s := range list {
		if *pack == "" || s.Pack == *pack {
			d := []rune(s.Description)
			if len(d) > 90 {
				d = append(d[:89], '…')
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", s.Ref(), string(d), strings.Join(s.Warnings, "; "))
		}
	}
	return tw.Flush()
}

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
