package forge

// This file joins the host to the line: issues in, changes out.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
)

// Import queues issues that are not on the line yet and returns the new
// items. An issue is taken once, even after its item finished.
func Import(f *factory.Foreman, issues []Issue) ([]*factory.Item, error) {
	have := Taken(f)
	out := []*factory.Item{}
	for _, is := range issues {
		if have[is.URL] != "" {
			continue
		}
		it, err := f.AddFrom(is.Title, is.Body, &factory.IssueRef{Number: is.Number, URL: is.URL})
		if err != nil {
			return out, err
		}
		have[is.URL] = it.ID
		out = append(out, it)
	}
	return out, nil
}

// Taken maps the address of each issue already on the line to its item.
func Taken(f *factory.Foreman) map[string]string {
	have := map[string]string{}
	for _, it := range f.Store.List() {
		if it.Issue != nil {
			have[it.Issue.URL] = it.ID
		}
	}
	return have
}

// OpenItem pushes an item's branch and opens a change for it: a draft unless
// the item reached the end of the line.
func OpenItem(ctx context.Context, c *Client, f *factory.Foreman, id string) (string, error) {
	it, err := f.Store.Get(id)
	if err != nil {
		return "", err
	}
	switch {
	case it.Change != "":
		return it.Change, nil
	case it.Branch == "":
		return "", errors.New("this item has no code yet")
	case c.Token == "":
		return "", fmt.Errorf("not signed in to %s. %s", c.Host, c.Login())
	}
	base, err := c.DefaultBranch(ctx)
	if err != nil {
		return "", err
	}
	head := "relay/" + it.ID
	if err := Push(ctx, f.Repo, "origin", it.Branch, head); err != nil {
		return "", err
	}
	link, err := c.OpenChange(ctx, Change{Title: it.Title, Body: Body(it), Head: head, Base: base, Draft: it.Status != factory.Done})
	if err != nil {
		return "", err
	}
	_, err = f.Store.Update(id, func(x *factory.Item) error { x.Change = link; return nil })
	return link, err
}

// Body describes an item to a reviewer: the ask, and what each station said.
func Body(it *factory.Item) string {
	var b strings.Builder
	if d := strings.TrimSpace(it.Description); d != "" {
		fmt.Fprintf(&b, "%s\n\n", d)
	}
	b.WriteString("## How it was checked\n\n| station | visit | by | result |\n|---|---|---|---|\n")
	for _, s := range it.History {
		if s.Ended.IsZero() {
			continue
		}
		by := s.Agent
		if by == "" {
			by = "-"
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", cell(s.Stage), s.Visit, cell(by), s.Result)
	}
	if it.CostUSD > 0 {
		fmt.Fprintf(&b, "\nMetered cost: $%.2f.\n", it.CostUSD)
	}
	if it.Issue != nil {
		fmt.Fprintf(&b, "\nCloses %s\n", Ref(it.Issue.Number))
	}
	return b.String()
}

func cell(s string) string { return strings.NewReplacer("|", "\\|", "\n", " ").Replace(s) }

// Watch queues issues that carry the intake label, until ctx ends. It reads
// the settings each round, so turning intake on or off needs no restart.
func Watch(ctx context.Context, f *factory.Foreman, open func(context.Context) (*Client, error), tick time.Duration) {
	var last time.Time
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		cfg, _ := f.Config()
		if in := cfg.Factory.Intake; in != nil && time.Since(last) >= Every(in) {
			last = time.Now()
			if err := pull(ctx, f, open, in.Label); err != nil && f.Log != nil {
				_, _ = fmt.Fprintf(f.Log, "intake: %v\n", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Every is how often intake looks for issues.
func Every(in *config.Intake) time.Duration {
	if in.EveryMinutes > 0 {
		return time.Duration(in.EveryMinutes) * time.Minute
	}
	return 2 * time.Minute
}

func pull(ctx context.Context, f *factory.Foreman, open func(context.Context) (*Client, error), label string) error {
	c, err := open(ctx)
	if err != nil {
		return err
	}
	issues, err := c.Issues(ctx, label)
	if err != nil {
		return err
	}
	_, err = Import(f, issues)
	return err
}
