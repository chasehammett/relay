package main

// relay skills: the skill library.

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/chasehammett/relay/internal/skills"
)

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
