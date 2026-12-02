package main

// relay view: render a run as a self-contained HTML page.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/chasehammett/relay/internal/view"
)

func cmdView(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("view", flag.ExitOnError)
	dir := fs.String("C", ".", "repository the run was in")
	out := fs.String("out", "", "where to write the page (default: report.html in the run directory)")
	open := fs.Bool("open", false, "open the page in a browser")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: relay view [-C dir] [-open] <run-id | run directory>")
	}
	runDir := fs.Arg(0)
	if _, err := os.Stat(filepath.Join(runDir, "report.json")); err != nil {
		root, gerr := exec.CommandContext(ctx, "git", "-C", *dir, "rev-parse", "--show-toplevel").Output()
		if gerr != nil {
			return fmt.Errorf("%s is not a run directory and %s is not a git repository", runDir, *dir)
		}
		runDir = filepath.Join(strings.TrimSpace(string(root)), ".relay", "runs", fs.Arg(0))
	}
	p, err := view.Load(runDir)
	if err != nil {
		return err
	}
	path := *out
	if path == "" {
		path = filepath.Join(runDir, "report.html")
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := view.Render(f, p); err != nil {
		_ = f.Close() // the render error is what matters
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(path)
	if *open {
		return openBrowser(ctx, path)
	}
	return nil
}

func openBrowser(ctx context.Context, path string) error {
	name := "xdg-open"
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		return exec.CommandContext(ctx, "cmd", "/c", "start", "", path).Start()
	}
	return exec.CommandContext(ctx, name, path).Start()
}
