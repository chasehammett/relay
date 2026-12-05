# 7. The Go in relay

Relay uses a small set of Go techniques again and again. Learn these and the whole codebase becomes readable. Every excerpt below is copied from the real code, with its file, so you can open it and see the surrounding context.

## 1. Interfaces: the seam everything plugs into

```go
// internal/agent/agent.go
type Agent interface {
	Name() string
	Run(ctx context.Context, req Request) (Result, error)
}
```

Any type with these two methods *is* an agent. There is no `implements` keyword; Go checks the methods. That's why a CLI, a Bedrock model, an OpenAI-compatible server and a test fake can all fill the same role, and why adding a new kind of agent touches no orchestration code.

Keep interfaces small. Two methods are easy to implement, fake and reason about.

**Optional interfaces.** Some agents know their provider and model, and some don't. Instead of forcing every agent to answer, relay checks at runtime:

```go
// internal/pipeline/tracing.go
if d, ok := a.(agent.Describer); ok {
	if v := d.Provider(); v != "" {
		span.SetAttributes(telemetry.ProviderName.String(v))
	}
```

`a.(agent.Describer)` is a **type assertion**: "does this agent also have `Provider()` and `Model()`?" `ok` is false if not, and nothing breaks.

## 2. A function that acts as an interface

```go
// internal/agent/agent.go
type Func struct {
	ID string
	F  func(ctx context.Context, req Request) (Result, error)
}

func (f Func) Run(ctx context.Context, req Request) (Result, error) {
	start := time.Now()
	r, err := f.F(ctx, req)
	if r.Duration == 0 {
		r.Duration = time.Since(start)
	}
	return r, err
}
```

`Func` wraps a plain function so it satisfies `Agent`. Tests use it to build a fake agent in a few lines, the same pattern as the standard library's `http.HandlerFunc`.

## 3. Goroutines, a WaitGroup, and a channel as a semaphore

The tasks in a wave run in parallel, but never more than `parallel` at once:

```go
// internal/pipeline/workers.go, in execute
sem := make(chan struct{}, p.Cfg.Parallel)
var wg sync.WaitGroup
for i, t := range wave {
	...
	wg.Add(1)
	go func(i int, t Task, slot int) {
		defer wg.Done()
		sem <- struct{}{}
		defer func() { <-sem }()
		outs[i] = p.runTask(ctx, round, t, slot)
	}(i, t, p.nextSlot)
	p.nextSlot++ // assigned in plan order, so runs are reproducible
}
wg.Wait()
```

Read it slowly:

- `go func(...)` starts a **goroutine**: a function running concurrently with the rest.
- `sem` is a **buffered channel** with room for `Parallel` items. Sending (`sem <- struct{}{}`) blocks when it is full, so at most `Parallel` goroutines get past that line at once. Receiving (`<-sem`) frees a slot. That makes the channel a **semaphore**. `struct{}` is used because it takes no memory; only the count matters.
- `wg` is a **WaitGroup**: `Add(1)` before each goroutine, `Done()` when it finishes, and `Wait()` blocks until all are done.
- Each goroutine writes only to its own `outs[i]`, so no two goroutines touch the same memory. That's why no lock is needed there.
- `i`, `t` and the slot are passed in as arguments, so each goroutine gets its own copy.

## 4. A mutex for shared state

Some things can't be split per goroutine. Git's repository metadata is one of them:

```go
// internal/workspace/repo.go
	// mu serialises every operation that changes git metadata: creating and
	// removing worktrees, and merging into integration. Git guards these with
	// lock files, so concurrent calls from parallel workers fail at random.
	// They take milliseconds; the agents themselves still run in parallel.
	mu sync.Mutex
```

```go
func (r *Repo) NewTask(ctx context.Context, name string) (dir, branch string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
```

`Lock` lets one goroutine in at a time, and `defer r.mu.Unlock()` guarantees the unlock however the function returns. The lock covers only the quick git step, not the agent's work, so parallelism isn't lost. Leaving this lock out was a real bug; see [When things fail](05-when-things-fail.md).

## 5. `context.Context`: stopping everything cleanly

Almost every function takes `ctx context.Context` as its first argument. A context carries a "stop now" signal down through every layer:

```go
// cmd/relay/main.go
ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
```

Pressing Ctrl-C cancels `ctx`. Every command relay starts uses `exec.CommandContext` (in `internal/gates/gates.go`, `internal/agent/cli.go` and others), which kills the process when the context is cancelled, and loops check `ctx.Err()` before doing more work. One signal at the top stops agents, gates and git commands everywhere.

Contexts also carry **deadlines**: `context.WithTimeout` gives every gate, every model tool command, and every agent call (`timeout_minutes`, default 30) a time limit.

## 6. Errors are values

Go has no exceptions. Functions return an `error`, and callers check it. Relay leans on two features:

**Sentinel errors** are named error values that callers can test for:

```go
// internal/pipeline/pipeline.go
var ErrBudget = errors.New("budget exhausted")
```

**Wrapping** adds detail without losing the original:

```go
return agent.Result{}, fmt.Errorf("%w ($%.2f of $%.2f)", ErrBudget, p.Ledger.Total(), b)
```

`%w` wraps `ErrBudget` inside a more detailed message. Later, anywhere up the call stack:

```go
// internal/pipeline/resilience.go
if errors.Is(err, ErrBudget) || ctx.Err() != nil {
```

`errors.Is` sees through the wrapping. That's how the resilience layer knows *never* to retry a budget error: retrying would just spend more money. `workspace.ErrConflict` works the same way, telling `attempt` that a merge conflicted rather than failed.

## 7. `defer`, including errors from `Close`

`defer` runs a line when the function returns, however it returns. Relay uses it for cleanup everywhere. One subtle case is a file you *write*: closing it can fail, and that failure matters, because the data may not have been saved.

```go
// internal/eval/eval.go
func Run(ctx context.Context, insts []Instance, solvers []Solver, o Options) (all []Record, err error) {
	...
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr // the results file is the deliverable; a failed flush must surface
		}
	}()
```

Because the return values are **named** (`all`, `err`), the deferred function can change `err` after the function body has finished. A close failure is reported instead of lost.

## 8. Generics

```go
// internal/eval/instance.go
func ReadJSONL[T any](path string) ([]T, error) {
```

`[T any]` makes this one function work for any type. Relay reads tasks with `ReadJSONL[Instance]` and results with `ReadJSONL[Record]`, with no duplicated code and no loss of type safety.

## 9. Testing techniques

- **Fakes, not mocks.** Tests pass `agent.Func` values that behave exactly as the test needs: fail twice then succeed, write a wrong fix, do nothing.
- **Real dependencies where it's cheap.** Pipeline tests use real git repositories in `t.TempDir()`. They test what really happens, not a model of it.
- **A fake server.** `internal/agent/openai_test.go` uses `httptest.NewServer` to speak the real OpenAI wire format, covering tool calls, authentication and 429 errors with no network access.
- **Table-driven tests.** Many tests loop over a map of inputs and expected results, for example `TestValidationErrors` in `internal/config/config_test.go`.
- **The race detector.** `go test -race` instruments memory access and reports two goroutines touching the same data without a lock. Every relay test runs with it in CI.

## Check yourself

1. In the semaphore excerpt, what would happen if `sem` were made with `make(chan struct{})`, that is, unbuffered?
2. Why does `execute` not need a mutex around `outs`?
3. What would go wrong if the resilience layer used `err == ErrBudget` instead of `errors.Is(err, ErrBudget)`?

<details><summary>Answers</summary>

1. An unbuffered send blocks until another goroutine receives. Nothing receives until a goroutine *finishes*, so every goroutine would block on its first send, waiting for each other forever: a deadlock. A semaphore needs at least one slot of buffer.
2. Each goroutine writes only to its own index `outs[i]`, and the slice isn't read until `wg.Wait()` returns. Different indexes of a slice are different memory.
3. The budget error is wrapped by `fmt.Errorf("%w ...")`, so it's a different value. `==` would be false, and relay would retry a budget failure, spending more money.

</details>

Next: [Exercises](08-exercises.md).
