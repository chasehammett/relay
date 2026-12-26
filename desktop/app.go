package main

// App is the desktop app's Go side: it opens a repository's line, serves
// the control panel on a loopback port with a fresh token, and points the
// window at it. Opening another folder stops the current line first,
// and work in progress runs again next time.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chasehammett/relay/internal/forge"
	"github.com/chasehammett/relay/internal/panel"
	"github.com/chasehammett/relay/internal/workspace"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const maxRecent = 8

// App is bound to the start page: its exported methods are callable from
// JavaScript as window.go.main.App.<Method>.
type App struct {
	ctx context.Context

	mu     sync.Mutex
	stop   context.CancelFunc
	done   chan struct{}
	folder string
	log    io.WriteCloser
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.log = openLog()
	if len(os.Args) > 1 {
		go func() { _ = a.open(os.Args[1]) }()
	}
}

func (a *App) shutdown(context.Context) {
	a.closeLine()
	if a.log != nil {
		_ = a.log.Close()
	}
}

// Version is the app's version, shown on the start page.
func (a *App) Version() string { return version }

// Recent lists the folders opened before, newest first, that still exist.
func (a *App) Recent() []string {
	var out []string
	for _, d := range loadPrefs().Recent {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// ChooseFolder asks for a repository and opens it. It returns an error
// message for the start page, or "" when the folder opened or the user
// cancelled.
func (a *App) ChooseFolder() string {
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Open a repository"})
	if err != nil || dir == "" {
		return ""
	}
	return errText(a.open(dir))
}

// Clone downloads a repository into ~/relay and opens it. It uses the git
// credentials already on this computer.
func (a *App) Clone(link string) string {
	link = strings.TrimSpace(link)
	_, project, err := forge.ParseRemote(link)
	if err != nil {
		return "That is not a repository address. Use one like https://github.com/owner/name."
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err.Error()
	}
	dir := filepath.Join(home, "relay", path.Base(project))
	if _, err := os.Stat(dir); err == nil {
		return dir + " already exists. Open it from there, or move it first."
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err.Error()
	}
	cmd := exec.CommandContext(a.ctx, "git", "clone", "--", link, dir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "Could not clone it: " + strings.TrimSpace(string(out))
	}
	return errText(a.open(dir))
}

// OpenFolder opens a folder from the recent list.
func (a *App) OpenFolder(dir string) string { return errText(a.open(dir)) }

// StartPage stops the line and shows the start page again.
func (a *App) StartPage() {
	a.closeLine()
	runtime.WindowSetTitle(a.ctx, "relay")
	runtime.WindowReloadApp(a.ctx)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// open starts the line for the repository dir belongs to and shows its
// panel. A repository with no relay.json, or one with no blueprint, is
// offered the starter config.
func (a *App) open(dir string) error {
	root, err := workspace.Root(a.ctx, dir)
	if err != nil {
		return fmt.Errorf("%s is not inside a git repository", dir)
	}
	cfg := filepath.Join(root, "relay.json")
	if _, err := os.Stat(cfg); errors.Is(err, os.ErrNotExist) {
		if !a.ask("This repository has no relay.json", "Create a starter config with the default factory line? You can change its agents on the Models page.") {
			return nil
		}
		if err := panel.InitFactory(cfg); err != nil {
			return err
		}
	}
	f, err := panel.Open(a.ctx, cfg, root, a.log)
	if errors.Is(err, panel.ErrNoBlueprint) {
		if !a.ask("relay.json has no factory line", "Add the default factory line to it?") {
			return nil
		}
		if err = panel.InitFactory(cfg); err == nil {
			f, err = panel.Open(a.ctx, cfg, root, a.log)
		}
	}
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = f.Store.Close()
		return err
	}
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	url := "http://" + ln.Addr().String() + "/#token=" + token

	a.closeLine()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.mu.Lock()
	a.stop, a.done, a.folder = stop, done, root
	a.mu.Unlock()
	go func() {
		defer close(done)
		if err := panel.Serve(ctx, f, ln, token, nil); err != nil && a.log != nil {
			fmt.Fprintf(a.log, "panel for %s: %v\n", root, err)
		}
		_ = f.Store.Close()
	}()
	rememberFolder(root)
	runtime.WindowSetTitle(a.ctx, "relay · "+filepath.Base(root))
	js, _ := json.Marshal(url)
	runtime.WindowExecJS(a.ctx, "location.replace("+string(js)+")")
	return nil
}

// closeLine stops the open line, if any, and waits for running stations.
func (a *App) closeLine() {
	a.mu.Lock()
	stop, done := a.stop, a.done
	a.stop, a.done, a.folder = nil, nil, ""
	a.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

func (a *App) ask(title, message string) bool {
	res, err := runtime.MessageDialog(a.ctx, runtime.MessageDialogOptions{
		Type: runtime.QuestionDialog, Title: title, Message: message,
		Buttons: []string{"Create", "Cancel"}, DefaultButton: "Create", CancelButton: "Cancel",
	})
	return err == nil && (res == "Create" || res == "Yes" || res == "Ok")
}

// prefs is what the app keeps between launches, in the user's config
// folder: the recently opened repositories.
type prefs struct {
	Recent []string `json:"recent"`
}

func prefsPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "relay", "desktop.json")
}

func loadPrefs() prefs {
	var p prefs
	if path := prefsPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &p)
		}
	}
	return p
}

func rememberFolder(dir string) {
	p := loadPrefs()
	recent := []string{dir}
	for _, d := range p.Recent {
		if d != dir && len(recent) < maxRecent {
			recent = append(recent, d)
		}
	}
	p.Recent = recent
	path := prefsPath()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	b, _ := json.MarshalIndent(p, "", "  ")
	_ = os.WriteFile(path, b, 0o600)
}

// openLog is where the line's progress goes: the user's cache folder, since
// an app launched from the Dock or Start menu has no terminal.
func openLog() io.WriteCloser {
	dir, err := os.UserCacheDir()
	if err != nil {
		return nopCloser{io.Discard}
	}
	_ = os.MkdirAll(filepath.Join(dir, "relay"), 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "relay", "desktop.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nopCloser{io.Discard}
	}
	return f
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
