// sim runs relay's software factory through scripted multi-agent scenarios
// and checks what happened. Every scenario starts a fresh git repository,
// writes a relay.json whose agents point at the persona server, queues work
// items and drives the real relay binary (factory add, run -until-idle,
// approve), then reads each item's record from .relay/factory and the
// personas' own counters.
//
//	go build -o /tmp/relay ./cmd/relay
//	go run ./examples/sim -relay /tmp/relay            # every scenario
//	go run ./examples/sim -relay /tmp/relay -only quorum -v
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Item is the part of relay's item record the checks read.
type Item struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Status  string         `json:"status"`
	Stage   string         `json:"stage"`
	Reason  string         `json:"reason"`
	Base    string         `json:"base"`
	Branch  string         `json:"branch"`
	Visits  map[string]int `json:"visits"`
	History []struct {
		Stage   string    `json:"stage"`
		Visit   int       `json:"visit"`
		Agent   string    `json:"agent"`
		Harness string    `json:"harness"`
		Result  string    `json:"result"`
		Summary string    `json:"summary"`
		Started time.Time `json:"started"`
		Ended   time.Time `json:"ended"`
	} `json:"history"`
}

// Run is what one scenario produced.
type Run struct {
	Repo     string
	Items    []Item
	Personas map[string]PersonaStats
	Events   string // events.jsonl
	Log      string // relay's output
	Rounds   int
	Wall     time.Duration
}

func (r *Run) count(status string) int {
	n := 0
	for _, it := range r.Items {
		if it.Status == status {
			n++
		}
	}
	return n
}

func (r *Run) agentsAt(stage string) map[string]int {
	out := map[string]int{}
	for _, it := range r.Items {
		for _, h := range it.History {
			if h.Stage == stage {
				out[h.Agent]++
			}
		}
	}
	return out
}

// Check is one expectation and whether it held.
type Check struct {
	What string `json:"what"`
	OK   bool   `json:"ok"`
	Got  string `json:"got"`
}

func expect(what string, ok bool, got string, args ...any) Check {
	return Check{What: what, OK: ok, Got: fmt.Sprintf(got, args...)}
}

// Scenario is one simulated line.
type Scenario struct {
	Name     string
	Why      string
	Personas []*Persona
	Config   func(url string) map[string]any
	Items    int
	Setup    func(repo string)
	MaxRound int
	Approve  bool
	Checks   func(r *Run) []Check
}

var (
	relayBin = flag.String("relay", "relay", "the relay binary")
	only     = flag.String("only", "", "run only scenarios whose name contains this")
	verbose  = flag.Bool("v", false, "print relay's output")
	jsonOut  = flag.String("json", "", "also write the results as JSON here")
)

var titles = []string{"Add a greeting", "CSV export", "Fix login redirect loop", "Rate limit the API", "Dark mode", "Audit log",
	"Password reset", "Webhook retries", "Search filters", "Bulk import", "Invite teammates", "Usage dashboard",
	"Two-factor login", "Export to PDF", "Slack alerts", "Archive projects"}

func main() {
	flag.Parse()
	// Scenarios run commands inside their own repositories, so a relative
	// path to the binary must be made absolute first.
	if p, err := exec.LookPath(*relayBin); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			*relayBin = abs
		}
	} else {
		fmt.Fprintf(os.Stderr, "sim: relay binary %q not found: %v\n", *relayBin, err)
		os.Exit(2)
	}
	var results []result
	failed := 0
	for _, sc := range scenarios() {
		if *only != "" && !strings.Contains(sc.Name, *only) {
			continue
		}
		res := runScenario(sc)
		if res.Failed > 0 {
			failed++
		}
		results = append(results, res)
	}
	fmt.Printf("\n%d scenarios, %d with failed checks\n", len(results), failed)
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(results, "", "  ")
		_ = os.WriteFile(*jsonOut, b, 0o644)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// runScenario serves the scenario's personas, runs it, prints the result
// and cleans up after a pass.
func runScenario(sc Scenario) result {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return result{Name: sc.Name, Why: sc.Why, Failed: 1, Checks: []Check{{What: "listen", Got: err.Error()}}}
	}
	url := "http://" + l.Addr().String()
	srv := &http.Server{Handler: NewServer(sc.Personas...)}
	go func() { _ = srv.Serve(l) }()
	r, err := run(sc, url)
	_ = srv.Shutdown(context.Background())
	res := result{Name: sc.Name, Why: sc.Why}
	if err != nil {
		res.Checks = []Check{{What: "scenario ran", Got: err.Error()}}
	} else {
		res.Checks = sc.Checks(r)
		if c, ok := verifyBranches(r); ok {
			res.Checks = append(res.Checks, c)
		}
		res.Run = summarize(r)
	}
	for _, c := range res.Checks {
		if !c.OK {
			res.Failed++
		}
	}
	print(res)
	if *verbose && r != nil {
		fmt.Println(r.Log)
	}
	switch {
	case r == nil:
	case res.Failed > 0 || *verbose:
		fmt.Printf("  repository kept for inspection: %s\n", r.Repo)
	default:
		_ = os.RemoveAll(r.Repo) // a passing scenario's repository is not needed
	}
	return res
}

type result struct {
	Name   string   `json:"name"`
	Why    string   `json:"why"`
	Checks []Check  `json:"checks"`
	Failed int      `json:"failed"`
	Run    *summary `json:"run,omitempty"`
}

type summary struct {
	Wall     string                  `json:"wall"`
	Rounds   int                     `json:"rounds"`
	Statuses map[string]int          `json:"statuses"`
	Visits   map[string]int          `json:"visits"`
	Personas map[string]PersonaStats `json:"personas"`
}

func summarize(r *Run) *summary {
	s := &summary{Wall: r.Wall.Round(100 * time.Millisecond).String(), Rounds: r.Rounds, Statuses: map[string]int{}, Visits: map[string]int{}, Personas: r.Personas}
	for _, it := range r.Items {
		s.Statuses[it.Status]++
		for k, v := range it.Visits {
			s.Visits[k] += v
		}
	}
	return s
}

func print(res result) {
	mark := "PASS"
	if res.Failed > 0 {
		mark = "FAIL"
	}
	fmt.Printf("\n[%s] %s: %s\n", mark, res.Name, res.Why)
	if res.Run != nil {
		var st []string
		for k, v := range res.Run.Statuses {
			st = append(st, fmt.Sprintf("%s %d", k, v))
		}
		sort.Strings(st)
		fmt.Printf("  %s in %s, %d rounds; visits %v\n", strings.Join(st, ", "), res.Run.Wall, res.Run.Rounds, res.Run.Visits)
		var names []string
		for n := range res.Run.Personas {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			p := res.Run.Personas[n]
			fmt.Printf("  %-12s req %3d (oai %d, anth %d) injected %d, max in flight %d, text calls %d/%d acted, compaction %d, verdicts %v\n",
				n, p.Requests, p.OpenAI, p.Anthropic, p.Injected, p.MaxInflight, p.TextCallsOK, p.TextCalls, p.Compacted, p.Verdicts)
		}
	}
	for _, c := range res.Checks {
		m := "ok  "
		if !c.OK {
			m = "FAIL"
		}
		fmt.Printf("  %s %s: %s\n", m, c.What, c.Got)
	}
}

func sh(dir string, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), fmt.Errorf("%s %s: timed out after %s", name, strings.Join(args, " "), timeout)
	}
	return out.String(), err
}

func run(sc Scenario, url string) (*Run, error) {
	repo, err := newRepo(sc, url)
	if err != nil {
		return nil, err
	}
	if err := queue(repo, sc.Items); err != nil {
		return nil, err
	}
	r := &Run{Repo: repo}
	start := time.Now()
	log, err := drive(r, sc)
	if err != nil {
		return nil, err
	}
	r.Wall = time.Since(start)
	r.Items = readItems(repo)
	r.Log = log
	ev, _ := os.ReadFile(filepath.Join(repo, ".relay", "factory", "events.jsonl"))
	r.Events = string(ev)
	r.Personas = map[string]PersonaStats{}
	for _, p := range sc.Personas {
		r.Personas[p.Name] = p.Snapshot()
	}
	return r, nil
}

// newRepo makes the scenario's repository with its relay.json committed.
func newRepo(sc Scenario, url string) (string, error) {
	repo, err := os.MkdirTemp("", "relay-sim-"+sc.Name+"-")
	if err != nil {
		return "", err
	}
	// A small Go module with one test, so the gates have real tests to run.
	_ = os.MkdirAll(filepath.Join(repo, "app"), 0o755)
	for name, body := range map[string]string{
		"README.md":       "# sim app\n\nTODO: everything\n",
		"go.mod":          "module simapp\n\ngo 1.22\n",
		"app/app.go":      "package app\n\n// Version is the app's version.\nconst Version = \"0.1\"\n",
		"app/app_test.go": "package app\n\nimport \"testing\"\n\nfunc TestVersion(t *testing.T) {\n\tif Version == \"\" {\n\t\tt.Fatal(\"no version\")\n\t}\n}\n",
	} {
		_ = os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644)
	}
	if sc.Setup != nil {
		sc.Setup(repo)
	}
	cfg, _ := json.MarshalIndent(sc.Config(url), "", "  ")
	_ = os.WriteFile(filepath.Join(repo, "relay.json"), cfg, 0o644)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=sim", "-c", "user.email=sim@example.com", "commit", "-q", "-m", "init"}} {
		if out, err := sh(repo, time.Minute, "git", args...); err != nil {
			return "", fmt.Errorf("git %v: %v: %s", args, err, out)
		}
	}
	return repo, nil
}

// queue adds n work items.
func queue(repo string, n int) error {
	for i := 0; i < n; i++ {
		t := titles[i%len(titles)]
		if i >= len(titles) {
			t = fmt.Sprintf("%s %d", t, i/len(titles)+1)
		}
		if out, err := sh(repo, time.Minute, *relayBin, "factory", "add", "-d", "Make "+strings.ToLower(t)+" work end to end.", t); err != nil {
			return fmt.Errorf("factory add: %v: %s", err, out)
		}
	}
	return nil
}

// drive runs the line until it is idle, approving human stations when the
// scenario says to, and returns relay's output.
func drive(r *Run, sc Scenario) (string, error) {
	var log strings.Builder
	maxRound := sc.MaxRound
	if maxRound == 0 {
		maxRound = 6
	}
	for r.Rounds = 1; r.Rounds <= maxRound; r.Rounds++ {
		out, err := sh(r.Repo, 6*time.Minute, *relayBin, "factory", "run", "-until-idle")
		log.WriteString(out)
		if err != nil && strings.Contains(err.Error(), "timed out") {
			return log.String(), err
		}
		active, waiting := tally(readItems(r.Repo))
		if len(waiting) > 0 && sc.Approve {
			for _, id := range waiting {
				o, _ := sh(r.Repo, time.Minute, *relayBin, "factory", "approve", id)
				log.WriteString(o)
			}
			continue
		}
		if active == 0 || strings.Contains(out, "line stopped") {
			break
		}
	}
	return log.String(), nil
}

// tally counts items still moving and lists those waiting for a human.
func tally(items []Item) (active int, waiting []string) {
	for _, it := range items {
		switch it.Status {
		case "queued", "running":
			active++
		case "waiting":
			waiting = append(waiting, it.ID)
		}
	}
	return active, waiting
}

func readItems(repo string) []Item {
	var out []Item
	paths, _ := filepath.Glob(filepath.Join(repo, ".relay", "factory", "items", "*", "item.json"))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var it Item
		if json.Unmarshal(b, &it) == nil {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// verifyBranches checks every shipped item without trusting relay's
// records: its branch must add a test file, and go test must pass on a
// fresh checkout of it. It reports false when nothing shipped.
func verifyBranches(r *Run) (Check, bool) {
	var done, tested, passing int
	var bad []string
	for _, it := range r.Items {
		if it.Status != "done" || it.Branch == "" {
			continue
		}
		done++
		files, _ := sh(r.Repo, time.Minute, "git", "diff", "--name-only", it.Base, it.Branch)
		if !strings.Contains(files, "_test.go") {
			bad = append(bad, it.Title+": no test file")
			continue
		}
		dir, err := os.MkdirTemp("", "relay-sim-verify-")
		if err != nil {
			bad = append(bad, err.Error())
			continue
		}
		if out, err := sh(r.Repo, time.Minute, "git", "worktree", "add", "-f", "--detach", dir, it.Branch); err != nil {
			bad = append(bad, it.Title+": checkout: "+out)
			continue
		}
		out, err := sh(dir, 3*time.Minute, "go", "test", "-count=1", "-v", "./...")
		_, _ = sh(r.Repo, time.Minute, "git", "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(dir)
		if err != nil {
			bad = append(bad, it.Title+": go test failed")
			continue
		}
		tested++
		passing += strings.Count(out, "--- PASS")
	}
	if done == 0 {
		return Check{}, false
	}
	return expect("independently: every shipped branch adds a test and go test passes on it", tested == done && len(bad) == 0,
		"%d/%d branches, %d tests passing %v", tested, done, passing, bad), true
}
