package factory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chasehammett/relay/internal/agent"
	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/workspace"
)

// Foreman moves items down the line. Each tick it starts every queued item
// whose stage has a free slot (its WIP limit), oldest first. A finished
// stage either passes the item on, sends it back to an earlier stage with
// feedback (rework), or fails it. Too many failures in a row stop the line
// until an operator starts it again: the andon cord.
type Foreman struct {
	Repo  string // repository root
	Store *Store

	vaultMu sync.Mutex // one vault writer at a time: notes share .tmp names
	// flow serialises scheduling with recording a result, so an item's
	// failure and the andon it may trigger land together: the scheduler
	// never sees the freed slot before the line is stopped.
	flow sync.Mutex
	Log  io.Writer
	// Relay runs relay stages; nil means the real pipeline (runRelay).
	Relay RelayFunc
	// Publish runs publish stages; nil when no host is connected.
	Publish PublishFunc
	// Every is the scheduling interval; default one second. A new item or
	// a decision wakes the foreman early.
	Every time.Duration

	mu      sync.Mutex
	cfg     *config.Config
	cfgPath string
	agents  *config.Builder
	newB    func(*config.Config) *config.Builder
	stopped bool
	why     string
	streak  int
	cancel  map[string]context.CancelFunc
	wg      sync.WaitGroup
	wake    chan struct{}
}

// NewForeman creates a foreman for repo using cfg's blueprint. build makes
// an agent builder for a config (config.NewBuilder in production).
func NewForeman(repo string, cfg *config.Config, cfgPath string, store *Store, build func(*config.Config) *config.Builder) (*Foreman, error) {
	if cfg.Factory == nil {
		return nil, errors.New("the config has no factory blueprint; add one with: relay init -factory")
	}
	return &Foreman{Repo: repo, Store: store, cfg: cfg, cfgPath: cfgPath, newB: build, agents: build(cfg),
		cancel: map[string]context.CancelFunc{}, wake: make(chan struct{}, 1), Log: io.Discard}, nil
}

func (f *Foreman) config() *config.Config {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

// Config returns the config in force and the file it came from.
func (f *Foreman) Config() (*config.Config, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, f.cfgPath
}

// SetConfig swaps in a new, validated config (from the control panel).
// Stages already running finish with the agents they started with.
func (f *Foreman) SetConfig(cfg *config.Config) error {
	if cfg.Factory == nil {
		return errors.New("the config has no factory blueprint")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	f.mu.Lock()
	f.cfg, f.agents = cfg, f.newB(cfg)
	f.mu.Unlock()
	if err := f.WriteVault(); err != nil {
		f.logf("vault: %v", err)
	}
	f.Wake()
	return nil
}

func (f *Foreman) relay() RelayFunc {
	if f.Relay != nil {
		return f.Relay
	}
	return f.runRelay
}

func (f *Foreman) logf(format string, args ...any) {
	fmt.Fprintf(f.Log, time.Now().Format("15:04:05")+" "+format+"\n", args...)
}

// Wake asks for a scheduling pass now.
func (f *Foreman) Wake() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Line reports whether the line is stopped, and why.
func (f *Foreman) Line() (stopped bool, why string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped, f.why
}

// Stop pulls the andon cord: no new stage starts until Start. Stages
// already running finish.
func (f *Foreman) Stop(why string) {
	f.mu.Lock()
	f.stopped, f.why = true, why
	f.mu.Unlock()
	f.Store.Emit(Event{Kind: "line", Status: "stopped", Detail: why})
	f.logf("line stopped: %s", why)
}

// Start restarts a stopped line and clears the failure streak.
func (f *Foreman) Start() {
	f.mu.Lock()
	f.stopped, f.why, f.streak = false, "", 0
	f.mu.Unlock()
	f.Store.Emit(Event{Kind: "line", Status: "running"})
	f.Wake()
}

// Add queues a new item at the first stage.
func (f *Foreman) Add(title, description string) (*Item, error) {
	return f.AddFrom(title, description, nil)
}

// AddFrom queues a work item that came from a tracker issue.
func (f *Foreman) AddFrom(title, description string, issue *IssueRef) (*Item, error) {
	cfg := f.config()
	base, err := workspace.Head(context.Background(), f.Repo)
	if err != nil {
		return nil, fmt.Errorf("the repository has no commits to build on: %w", err)
	}
	it, err := f.Store.Add(title, description, cfg.Factory.Stages[0].Name)
	if err != nil {
		return nil, err
	}
	it, err = f.Store.Update(it.ID, func(x *Item) error { x.Base, x.Issue = base, issue; return nil })
	f.vaultItem(it)
	f.Wake()
	return it, err
}

// Run schedules until ctx ends, then waits for running stages to stop.
func (f *Foreman) Run(ctx context.Context) {
	f.refreshVault()
	every := f.Every
	if every <= 0 {
		every = time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		f.schedule(ctx)
		select {
		case <-ctx.Done():
			f.wg.Wait()
			return
		case <-t.C:
		case <-f.wake:
		}
	}
}

// RunUntilIdle schedules until nothing is queued or running (items waiting
// for a human do not count), or the line stops.
func (f *Foreman) RunUntilIdle(ctx context.Context) error {
	f.refreshVault()
	every := f.Every
	if every <= 0 {
		every = 200 * time.Millisecond
	}
	for {
		f.schedule(ctx)
		busy := false
		for _, it := range f.Store.List() {
			if it.Status == Queued || it.Status == Running {
				busy = true
				break
			}
		}
		stopped, why := f.Line()
		f.mu.Lock()
		inflight := len(f.cancel)
		f.mu.Unlock()
		if !busy || (stopped && inflight == 0) {
			f.wg.Wait()
			if stopped {
				return fmt.Errorf("line stopped: %s", why)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			f.wg.Wait()
			return ctx.Err()
		case <-time.After(every):
		case <-f.wake:
		}
	}
}

// schedule starts every queued item that has a free slot in its stage.
func (f *Foreman) schedule(ctx context.Context) {
	f.flow.Lock()
	defer f.flow.Unlock()
	if stopped, _ := f.Line(); stopped || ctx.Err() != nil {
		return
	}
	cfg := f.config()
	bp := cfg.Factory
	items := f.Store.List()
	sort.Slice(items, func(i, j int) bool { return items[i].Created.Before(items[j].Created) })
	busy := map[string]int{}
	for _, it := range items {
		if it.Status == Running {
			busy[it.Stage]++
		}
	}
	for _, it := range items {
		if it.Status != Queued || time.Now().Before(it.NotBefore) {
			continue
		}
		i := bp.Index(it.Stage)
		if i < 0 {
			f.fail(it.ID, fmt.Sprintf("stage %q is no longer in the blueprint", it.Stage))
			continue
		}
		st := bp.Stages[i]
		if st.Kind == config.StageHuman {
			f.enterHuman(it.ID, st)
			continue
		}
		if busy[st.Name] >= bp.StageWIP(st) {
			continue
		}
		if f.start(ctx, it, st) {
			busy[st.Name]++
		}
	}
}

// start moves a queued item into its station and runs the station in the
// background. It reports whether the item started.
func (f *Foreman) start(ctx context.Context, it *Item, st config.Stage) bool {
	f.mu.Lock()
	_, leaving := f.cancel[it.ID]
	f.mu.Unlock()
	if leaving { // canceled and retried, but the old visit has not stopped yet
		return false
	}
	visit := it.Visits[st.Name] + 1
	ag, err := f.stageAgent(st, visit-1)
	if err != nil {
		f.fail(it.ID, err.Error())
		return false
	}
	step := Step{Stage: st.Name, Visit: visit, Started: time.Now()}
	who := st.Kind
	if len(st.Panel) > 0 {
		step.Agent, who = "panel: "+strings.Join(st.Panel, ", "), "panel"
		step.Harness = "panel"
	}
	if ag != nil {
		step.Agent, who = ag.Name(), ag.Name()
		step.Harness = agent.HarnessOf(ag)
	}
	started, err := f.Store.Update(it.ID, func(x *Item) error {
		if x.Status != Queued || x.Stage != st.Name {
			return errSkip
		}
		x.Status, x.NotBefore = Running, time.Time{}
		x.Visits[st.Name] = visit
		x.History = append(x.History, step)
		return nil
	})
	if err != nil {
		return false
	}
	sctx, cancel := context.WithCancel(ctx)
	f.mu.Lock()
	f.cancel[it.ID] = cancel
	f.mu.Unlock()
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		defer cancel()
		f.logf("%s: %s visit %d (%s)", started.ID, st.Name, visit, who)
		o := f.runStage(sctx, started, st, visit, ag)
		if ctx.Err() != nil && o.result != "pass" {
			o.result, o.summary = interrupted, "relay stopped while this station ran"
		}
		f.mu.Lock()
		delete(f.cancel, started.ID)
		f.mu.Unlock()
		f.finish(started.ID, st, visit, o)
		f.Wake()
	}()
	return true
}

var errSkip = errors.New("skip")

// stageAgent resolves the cascade entry for a visit. nil means the stage
// kind's default (roles.worker for relay stages, none for gates).
func (f *Foreman) stageAgent(st config.Stage, visit int) (agent.Agent, error) {
	name := st.AgentFor(visit)
	if name == "" || len(st.Panel) > 0 {
		return nil, nil
	}
	f.mu.Lock()
	b := f.agents
	f.mu.Unlock()
	return b.Get(name)
}

func (f *Foreman) runStage(ctx context.Context, it *Item, st config.Stage, visit int, ag agent.Agent) outcome {
	switch st.Kind {
	case config.StageAgent:
		return f.runAgentStage(ctx, it, st, visit, ag)
	case config.StageGate:
		return f.runGateStage(ctx, it, st, visit)
	case config.StagePublish:
		return f.runPublishStage(ctx, it, st)
	case config.StageRelay:
		return f.runRelayStage(ctx, it, st, visit, ag)
	}
	return outcome{result: "error", summary: "unknown stage kind " + st.Kind}
}

// finish records a stage visit's outcome and moves the item on.
func (f *Foreman) finish(id string, st config.Stage, visit int, o outcome) {
	var art string
	if o.artifact != "" {
		it, err := f.Store.Get(id)
		if err == nil {
			name := fmt.Sprintf("%s-%d.md", st.Name, it.Visits[st.Name])
			art, _ = f.Store.WriteArtifact(id, name, o.artifact)
		}
	}
	bp := f.config().Factory
	var final string
	var lesson *Lesson
	f.flow.Lock()
	it, err := f.Store.Update(id, func(x *Item) error {
		// Canceled, or canceled and queued again: this visit no longer counts.
		if x.Status != Running || x.Stage != st.Name || x.Visits[st.Name] != visit {
			return errSkip
		}
		record(x, st, o, art)
		final = advance(x, bp, st, o.result, o.summary)
		if (o.result == "fail" || o.result == "rejected") && x.Status == Queued && x.Stage == st.OnFail {
			lesson = &Lesson{Time: time.Now(), From: st.Name, To: st.OnFail, Item: x.ID, Points: lessonPoints(o.summary)}
		}
		return nil
	})
	if err == nil {
		// The lesson lands before the scheduler can start the station it
		// is for, so the very next visit reads it.
		if lesson != nil && bp.Lessons {
			f.Store.AddLesson(*lesson)
		}
		f.count(final)
	}
	f.flow.Unlock()
	if err != nil {
		return
	}
	f.vaultItem(it)
	f.logf("%s: %s %s -> %s %s", id, st.Name, o.result, it.Stage, it.Status)
}

// record closes the open visit with its outcome and adds its cost, run and
// branch to the item.
func record(x *Item, st config.Stage, o outcome, art string) {
	n := len(x.History) - 1
	if n >= 0 && x.History[n].Stage == st.Name && x.History[n].Ended.IsZero() {
		h := &x.History[n]
		h.Ended, h.Result, h.Summary, h.Artifact = time.Now(), o.result, truncate(o.summary, 4000), art
		h.RunID, h.CostUSD, h.Tokens = o.runID, o.cost, o.tokens
		if o.agent != "" {
			h.Agent = o.agent
		}
	}
	x.CostUSD += o.cost
	if o.runID != "" {
		x.RunIDs = append(x.RunIDs, o.runID)
	}
	if o.branch != "" {
		x.Branch = o.branch
	}
}

// interrupted is a visit relay itself cut short by stopping. It runs again
// and does not count as an error.
const interrupted = "interrupted"

// advance applies a stage result to an item and returns the item's new
// status if it reached the end (done or failed), else "".
func advance(x *Item, bp *config.Factory, st config.Stage, result, summary string) string {
	switch result {
	case "pass", "approved":
		return passOn(x, bp, st)
	case "fail", "rejected":
		return sendBack(x, st, summary)
	case interrupted:
		x.Status = Queued
		return ""
	}
	return retryStation(x, st, summary)
}

func passOn(x *Item, bp *config.Factory, st config.Stage) string {
	x.Feedback = ""
	i := bp.Index(st.Name)
	if i < 0 || i == len(bp.Stages)-1 {
		x.Status = Done
		return Done
	}
	x.Stage, x.Status = bp.Stages[i+1].Name, Queued
	return ""
}

// sendBack reworks the item at OnFail while the limit allows, else fails it.
func sendBack(x *Item, st config.Stage, summary string) string {
	fails := x.count(st.Name, isFail)
	if st.OnFail != "" && fails <= st.Rework() {
		x.Stage, x.Status = st.OnFail, Queued
		x.Feedback = fmt.Sprintf("From %s (failure %d of %d allowed):\n\n%s", st.Name, fails, st.Rework(), summary)
		return ""
	}
	x.Status = Failed
	if st.OnFail != "" {
		x.Reason = fmt.Sprintf("%s failed %d times; the rework limit is %d", st.Name, fails, st.Rework())
	} else {
		x.Reason = fmt.Sprintf("%s failed: %s", st.Name, firstLine(summary))
	}
	return Failed
}

// retryStation handles an error: the station broke, not the work. It is
// retried twice before the item fails.
func retryStation(x *Item, st config.Stage, summary string) string {
	errs := x.count(st.Name, func(r string) bool { return r == "error" })
	if errs <= 2 {
		x.Status = Queued
		x.NotBefore = time.Now().Add(retryDelay * time.Duration(1<<(errs-1)))
		return ""
	}
	x.Status = Failed
	x.Reason = fmt.Sprintf("%s errored %d times: %s", st.Name, errs, firstLine(summary))
	return Failed
}

// retryDelay is the wait before the first retry of a station that errored;
// it doubles for the second. A variable so tests can shorten it.
var retryDelay = 5 * time.Second

// count is how many of a stage's visits had a matching result. Results a
// Retry marked do not match: a retried stage starts with fresh budgets.
func (it *Item) count(stage string, match func(string) bool) int {
	n := 0
	for _, h := range it.History {
		if h.Stage == stage && !strings.HasSuffix(h.Result, "-retried") && match(h.Result) {
			n++
		}
	}
	return n
}

// count tracks failures in a row and pulls the andon cord at the limit.
func (f *Foreman) count(final string) {
	switch final {
	case Done:
		f.mu.Lock()
		f.streak = 0
		f.mu.Unlock()
	case Failed:
		f.mu.Lock()
		f.streak++
		n, limit := f.streak, f.cfg.Factory.Andon()
		f.mu.Unlock()
		if limit > 0 && n >= limit {
			f.Stop(fmt.Sprintf("%d items failed in a row; check the failing stage, then start the line", n))
		}
	}
}

func (f *Foreman) fail(id, reason string) {
	_, err := f.Store.Update(id, func(x *Item) error { x.Status, x.Reason = Failed, reason; return nil })
	if err == nil {
		f.count(Failed)
	}
}

// enterHuman parks an item at a human stage.
func (f *Foreman) enterHuman(id string, st config.Stage) {
	it, err := f.Store.Update(id, func(x *Item) error {
		if x.Status != Queued {
			return errSkip
		}
		x.Status = Waiting
		x.Visits[st.Name]++
		x.History = append(x.History, Step{Stage: st.Name, Visit: x.Visits[st.Name], Started: time.Now()})
		return nil
	})
	if err == nil {
		f.vaultItem(it)
	}
}

// Decide approves or rejects an item waiting at a human stage. A rejection
// note becomes the rework feedback.
func (f *Foreman) Decide(id string, approve bool, note string) (*Item, error) {
	bp := f.config().Factory
	var final string
	var lesson *Lesson
	f.flow.Lock()
	defer f.flow.Unlock()
	it, err := f.Store.Update(id, func(x *Item) error {
		if x.Status != Waiting {
			return fmt.Errorf("item %s is not waiting for a decision (it is %s)", id, x.Status)
		}
		i := bp.Index(x.Stage)
		if i < 0 {
			return fmt.Errorf("stage %q is no longer in the blueprint", x.Stage)
		}
		st := bp.Stages[i]
		result := "approved"
		if !approve {
			result = "rejected"
			if note == "" {
				note = "rejected by the operator"
			}
		}
		if n := len(x.History) - 1; n >= 0 && x.History[n].Ended.IsZero() {
			x.History[n].Ended, x.History[n].Result, x.History[n].Summary = time.Now(), result, note
		}
		final = advance(x, bp, st, result, note)
		if !approve && x.Status == Queued && st.OnFail != "" && x.Stage == st.OnFail {
			lesson = &Lesson{Time: time.Now(), From: st.Name, To: st.OnFail, Item: x.ID, Points: lessonPoints(note)}
		}
		return nil
	})
	if err == nil {
		if lesson != nil && bp.Lessons {
			f.Store.AddLesson(*lesson)
		}
		f.vaultItem(it)
		f.count(final)
		f.Wake()
	}
	return it, err
}

// Cancel stops an item wherever it is.
func (f *Foreman) Cancel(id string) (*Item, error) {
	it, err := f.Store.Update(id, func(x *Item) error {
		if !x.Active() {
			return fmt.Errorf("item %s already ended (%s)", id, x.Status)
		}
		x.Status, x.Reason = Canceled, "canceled by the operator"
		if n := len(x.History) - 1; n >= 0 && x.History[n].Ended.IsZero() {
			x.History[n].Ended, x.History[n].Result = time.Now(), "canceled"
		}
		return nil
	})
	if err == nil {
		f.mu.Lock()
		if c, ok := f.cancel[id]; ok {
			c()
		}
		f.mu.Unlock()
	}
	if err == nil {
		f.vaultItem(it)
	}
	return it, err
}

// Retry puts a failed or canceled item back in the queue at the stage where
// it stopped, with fresh rework and error budgets for that stage.
func (f *Foreman) Retry(id string) (*Item, error) {
	it, err := f.Store.Update(id, func(x *Item) error {
		if x.Active() || x.Status == Done {
			return fmt.Errorf("item %s is %s; only failed or canceled items can be retried", id, x.Status)
		}
		for i := range x.History {
			if x.History[i].Stage == x.Stage && x.History[i].Result != "pass" && x.History[i].Result != "approved" {
				x.History[i].Result += "-retried"
			}
		}
		x.Status, x.Reason = Queued, ""
		return nil
	})
	if err == nil {
		f.Wake()
	}
	if err == nil {
		f.vaultItem(it)
	}
	return it, err
}

// refreshVault rewrites the whole vault, logging rather than failing.
func (f *Foreman) refreshVault() {
	if err := f.WriteVault(); err != nil {
		f.logf("vault: %v", err)
	}
}
