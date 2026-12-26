package main

// relay setup:   pick open-weight models for this machine and wire them in
// relay factory: add, inspect and decide work items; run the line headless
// relay serve:   the line plus the web control panel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/factory"
	"github.com/chasehammett/relay/internal/models"
	"github.com/chasehammett/relay/internal/server"
	"github.com/chasehammett/relay/internal/workspace"
)

func cmdSetup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config to add the agents to")
	dir := fs.String("C", ".", "repository (serving files go in .relay/serve)")
	backend := fs.String("backend", "", "vllm or ollama (default: vllm with an NVIDIA GPU and Docker, else ollama)")
	small := fs.String("small", "", "catalog id for cheap stations and first builds")
	big := fs.String("big", "", "catalog id for reviews and reworks")
	host := fs.String("host", "", "host the model servers are reached at (default localhost)")
	write := fs.Bool("write", false, "write the files and merge the agents into the config")
	list := fs.Bool("list", false, "list the model catalog")
	replace := fs.Bool("replace", false, "replace existing agents with the same names")
	_ = fs.Parse(args)

	if *list {
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tMODEL\tOLLAMA\tVLLM VRAM\tLICENSE")
		for _, m := range models.Catalog {
			ol, vl := "-", "-"
			if m.OllamaTag != "" {
				ol = fmt.Sprintf("%s (%d GB)", m.OllamaTag, m.OllamaMemGiB)
			}
			if m.VLLMRepo != "" {
				vl = fmt.Sprintf("%d GB", m.VLLMMemGiB)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.ID, m.Name, ol, vl, m.License)
		}
		return tw.Flush()
	}
	hw := models.Detect(ctx, nil)
	fmt.Println("machine:", hw.Describe())
	p, err := models.Choose(hw, models.Options{Backend: *backend, Small: *small, Big: *big, Host: *host})
	if err != nil {
		return err
	}
	fmt.Printf("\nbackend: %s\n", p.Backend)
	for _, s := range p.Servers {
		fmt.Printf("  agent %-12s %s at %s, %d slots\n", s.Agent, s.Model.Name, s.BaseURL, s.Slots)
	}
	fmt.Printf("  cheap stations and first builds: %s; reviews and reworks: %s\n", p.Small, p.Big)
	for _, n := range p.Notes {
		fmt.Println("  note:", n)
	}
	if !*write {
		fmt.Println("\nnothing written; run again with -write to add these agents and write the serving files.")
		return nil
	}
	root, err := workspace.Root(ctx, *dir)
	if err != nil {
		root = *dir
	}
	wrote, err := models.Apply(p, root, *cfgPath, factory.DefaultBlueprint, *replace)
	if err != nil {
		return err
	}
	fmt.Println()
	for _, w := range wrote {
		fmt.Println("wrote", w)
	}
	fmt.Println("\nstart serving:")
	for _, c := range p.Commands {
		fmt.Println("  " + c)
	}
	fmt.Println("then: relay doctor, and relay serve")
	return nil
}

// openFactory loads the config, the repository and the store.
func openFactory(ctx context.Context, cfgPath, dir string) (*factory.Foreman, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	if cfg.Factory == nil {
		return nil, fmt.Errorf("%s has no factory blueprint; add the default one with relay init -factory -c %s, or run relay setup -write", cfgPath, cfgPath)
	}
	root, err := workspace.Root(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("%s is not inside a git repository: %w", dir, err)
	}
	store, err := factory.OpenStore(filepath.Join(root, ".relay", "factory"))
	if err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(cfgPath)
	f, err := factory.NewForeman(root, cfg, abs, store, func(c *config.Config) *config.Builder {
		return config.NewBuilder(ctx, c, nil)
	})
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	f.Log = os.Stderr
	return f, nil
}

const factoryUsage = `relay factory: work items on the line

  relay factory add [-d description] "title"     queue a work item
  relay factory ls                                every item and where it is
  relay factory show <id>                         one item's history
  relay factory approve <id> [-note text]         pass a human station
  relay factory reject <id> -note "what to fix"   send it back
  relay factory retry <id> | cancel <id>
  relay factory run [-until-idle]                 run the line without the panel
  relay factory graph [-format mermaid|dot]       draw the blueprint as a graph
  relay factory lint                              warn about blueprint shapes that are probably mistakes
  relay factory vault                             rewrite .relay/vault, the line as an ICM / Obsidian vault
  relay factory lessons [-stage name]             what sent work back, which stations read before they start

Common flags: -c relay.json -C dir. While relay serve runs it owns the line;
pass -server http://127.0.0.1:7070 (or set RELAY_SERVER, and RELAY_TOKEN if
it needs one) to send these commands to it instead.
`

// factoryArgs are a factory subcommand's parsed arguments.
type factoryArgs struct {
	sub, desc, note, stage string
	pos                    []string
	idle                   bool
}

// id is the single item id the command needs.
func (a factoryArgs) id() (string, error) {
	if len(a.pos) != 1 {
		return "", fmt.Errorf("relay factory %s needs one item id", a.sub)
	}
	return a.pos[0], nil
}

func cmdFactory(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Print(factoryUsage)
		return nil
	}
	a := factoryArgs{sub: args[0]}
	fs := flag.NewFlagSet("factory "+a.sub, flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository")
	fs.StringVar(&a.desc, "d", "", "description (add)")
	fs.StringVar(&a.note, "note", "", "note (approve, reject)")
	fs.BoolVar(&a.idle, "until-idle", false, "run: stop when nothing is queued or running")
	srv := fs.String("server", os.Getenv("RELAY_SERVER"), "send the command to a running relay serve")
	format := fs.String("format", "mermaid", "graph: mermaid or dot")
	fs.StringVar(&a.stage, "stage", "", "lessons: only those for this station")
	a.pos = parseInterspersed(fs, args[1:])

	switch a.sub {
	case "graph", "lint":
		return blueprintCommand(os.Stdout, a.sub, *cfgPath, *format)
	}
	if *srv != "" {
		return remoteFactory(*srv, a)
	}
	f, err := openFactory(ctx, *cfgPath, *dir)
	if err != nil {
		if strings.Contains(err.Error(), "already open") {
			return fmt.Errorf("%w\nsend the command to it instead: relay factory %s -server http://127.0.0.1:7070 <args>", err, a.sub)
		}
		return err
	}
	defer func() { _ = f.Store.Close() }()
	return localFactory(ctx, f, a)
}

func localFactory(ctx context.Context, f *factory.Foreman, a factoryArgs) error {
	switch a.sub {
	case "add":
		it, err := f.Add(strings.Join(a.pos, " "), a.desc)
		if err != nil {
			return err
		}
		fmt.Printf("queued %s at %s\n", it.ID, it.Stage)
		return nil
	case "ls", "list":
		return printItems(os.Stdout, f.Store.List())
	case "vault":
		if err := f.WriteVault(); err != nil {
			return err
		}
		fmt.Printf("wrote %s (open it in Obsidian, or start at AGENTS.md)\n", f.VaultDir())
		return nil
	case "lessons":
		return printLessons(os.Stdout, f.Store.AllLessons(), a.stage)
	case "run":
		if a.idle {
			err := f.RunUntilIdle(ctx)
			_ = printItems(os.Stdout, f.Store.List())
			return err
		}
		fmt.Fprintln(os.Stderr, "running the line; Ctrl-C to stop (running stations finish first)")
		f.Run(ctx)
		return nil
	}
	actions := map[string]func(string) (*factory.Item, error){
		"show":    f.Store.Get,
		"approve": func(id string) (*factory.Item, error) { return f.Decide(id, true, a.note) },
		"reject":  func(id string) (*factory.Item, error) { return f.Decide(id, false, a.note) },
		"retry":   f.Retry,
		"cancel":  f.Cancel,
	}
	do, ok := actions[a.sub]
	if !ok {
		return fmt.Errorf("unknown factory command %q\n\n%s", a.sub, factoryUsage)
	}
	id, err := a.id()
	if err != nil {
		return err
	}
	it, err := do(id)
	if err != nil {
		return err
	}
	printItem(os.Stdout, it)
	return nil
}

func printItems(w io.Writer, items []*factory.Item) error {
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tSTAGE\tCOST\tTITLE")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t$%.3f\t%s\n", it.ID, it.Status, it.Stage, it.CostUSD, it.Title)
	}
	return tw.Flush()
}

func printItem(w io.Writer, it *factory.Item) {
	fmt.Fprintf(w, "%s  %s\nstatus %s at %s, cost $%.3f\n", it.ID, it.Title, it.Status, it.Stage, it.CostUSD)
	if it.Reason != "" {
		fmt.Fprintln(w, "reason:", it.Reason)
	}
	if it.Branch != "" {
		fmt.Fprintln(w, "code on:", it.Branch)
	}
	for _, h := range it.History {
		end := "running"
		if it.Status == factory.Waiting {
			end = "waiting for a decision"
		}
		if !h.Ended.IsZero() {
			end = h.Result + " in " + h.Ended.Sub(h.Started).Round(time.Second).String()
		}
		fmt.Fprintf(w, "  %-14s visit %d  %-10s %s", h.Stage, h.Visit, h.Agent, end)
		if h.Artifact != "" {
			fmt.Fprintf(w, "  (%s)", h.Artifact)
		}
		fmt.Fprintln(w)
		if s := strings.TrimSpace(h.Summary); s != "" && h.Result != "pass" {
			fmt.Fprintf(w, "      %s\n", strings.ReplaceAll(firstN(s, 300), "\n", "\n      "))
		}
	}
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// remote is a client for a running relay serve.
type remote struct{ base string }

func (r remote) call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, r.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t := os.Getenv("RELAY_TOKEN"); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		return fmt.Errorf("%s: %s", resp.Status, e.Error)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// remoteFactory sends a factory command to a running relay serve.
func remoteFactory(base string, a factoryArgs) error {
	r := remote{strings.TrimRight(base, "/")}
	var it factory.Item
	switch a.sub {
	case "add":
		if err := r.call("POST", "/api/items", map[string]string{"title": strings.Join(a.pos, " "), "description": a.desc}, &it); err != nil {
			return err
		}
		fmt.Printf("queued %s at %s\n", it.ID, it.Stage)
		return nil
	case "ls", "list":
		var st struct{ Items []*factory.Item }
		if err := r.call("GET", "/api/state", nil, &st); err != nil {
			return err
		}
		return printItems(os.Stdout, st.Items)
	case "run":
		return errors.New("relay serve is already running the line")
	case "vault", "lessons":
		return fmt.Errorf("relay serve keeps .relay/vault up to date while it runs; read it there (lessons are in .relay/vault/LESSONS.md)")
	case "show", "approve", "reject", "retry", "cancel":
	default:
		return fmt.Errorf("unknown factory command %q", a.sub)
	}
	id, err := a.id()
	if err != nil {
		return err
	}
	if a.sub == "show" {
		err = r.call("GET", "/api/items/"+id, nil, &it)
	} else {
		err = r.call("POST", "/api/items/"+id+"/"+a.sub, map[string]string{"note": a.note}, &it)
	}
	if err != nil {
		return err
	}
	printItem(os.Stdout, &it)
	return nil
}

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository")
	addr := fs.String("addr", "127.0.0.1:7070", "listen address; anything but loopback requires a token")
	token := fs.String("token", os.Getenv("RELAY_TOKEN"), "token the panel and API require (default: none on loopback, generated otherwise)")
	openUI := fs.Bool("open", false, "open the panel in a browser")
	_ = fs.Parse(args)

	f, err := openFactory(ctx, *cfgPath, *dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Store.Close() }()
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("-addr: %w", err)
	}
	if *token == "" && !isLoopback(host) {
		b := make([]byte, 18)
		_, _ = rand.Read(b)
		*token = hex.EncodeToString(b)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	url := "http://" + ln.Addr().String() + "/"
	if *token != "" {
		url += "#token=" + *token
	}
	return servePanel(ctx, f, ln, *token, url, *openUI, nil)
}

// servePanel runs the line and the panel until ctx ends. ready, if set, is
// called with the panel URL once it is serving (relay desktop uses it).
func servePanel(ctx context.Context, f *factory.Foreman, ln net.Listener, token, url string, openUI bool, ready func(string)) error {
	srv := &http.Server{Handler: (&server.Server{F: f, Token: token}).Handler(), ReadHeaderTimeout: 10 * time.Second}
	lctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() { f.Run(lctx); close(done) }()
	go func() {
		<-lctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(os.Stderr, "relay control panel: %s\n", url)
	if token != "" {
		fmt.Fprintln(os.Stderr, "the link carries the token; keep it private. Behind a public address, put TLS in front (Caddy, nginx) or reach it over an SSH tunnel.")
	}
	if openUI {
		_ = openBrowser(ctx, url)
	}
	if ready != nil {
		ready(url)
	}
	err := srv.Serve(ln)
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// blueprintCommand draws or lints the blueprint. It reads only the config,
// so it works while relay serve owns the line.
func blueprintCommand(w io.Writer, sub, cfgPath, format string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Factory == nil {
		return fmt.Errorf("%s has no factory blueprint", cfgPath)
	}
	if sub == "lint" {
		warns := cfg.Factory.Lint()
		if len(warns) == 0 {
			fmt.Fprintln(w, "blueprint ok: no warnings")
			return nil
		}
		for _, l := range warns {
			fmt.Fprintln(w, "warning: "+l)
		}
		return fmt.Errorf("%d blueprint warning(s)", len(warns))
	}
	switch format {
	case "mermaid":
		fmt.Fprint(w, cfg.Factory.Mermaid())
	case "dot":
		fmt.Fprint(w, cfg.Factory.DOT())
	default:
		return fmt.Errorf("unknown -format %q (want mermaid or dot)", format)
	}
	return nil
}

func printLessons(w io.Writer, all []factory.Lesson, stage string) error {
	n := 0
	for i := len(all) - 1; i >= 0; i-- {
		l := all[i]
		if stage != "" && l.To != stage {
			continue
		}
		n++
		fmt.Fprintf(w, "%s  %s -> %s  %s\n", l.Time.Format("2006-01-02 15:04"), l.From, l.To, l.Item)
		for _, p := range l.Points {
			fmt.Fprintf(w, "    - %s\n", p)
		}
	}
	if n == 0 {
		fmt.Fprintln(w, "no lessons yet (set \"lessons\": true in the factory block to record them)")
	}
	return nil
}

// parseInterspersed parses flags wherever they appear, so
// "relay factory approve <id> -server URL" works as well as the flags-first
// order the flag package expects. A lone "--" ends flag parsing.
func parseInterspersed(fs *flag.FlagSet, args []string) []string {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var pos []string
	for {
		_ = fs.Parse(args)
		rest := fs.Args()
		if len(rest) == 0 {
			return append(pos, tail...)
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}
