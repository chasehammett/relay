// Running a test command and parsing per-test results.

package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Status of one test in one run.
type Status string

const (
	Pass Status = "pass"
	Fail Status = "fail"
	Skip Status = "skip"
)

// Parsers turn test-command output into per-test statuses.
const (
	ParserGoTest = "gotest" // `go test -json` events, keyed "<package>::<TestName>"
	ParserExit   = "exit"   // whole command is one test named "suite", pass iff exit 0
)

// SuiteTest is the single test name used by the exit parser.
const SuiteTest = "suite"

// DefaultGoTestCmd runs every package with caching off so results are real.
var DefaultGoTestCmd = []string{"go", "test", "-json", "-count=1", "./..."}

// TestRun is the outcome of running a test command once.
type TestRun struct {
	Results map[string]Status
	Output  string // raw output tail, for debugging
	Elapsed time.Duration
}

// RunTests executes cmd in dir and parses its results. A non-zero exit is
// expected when tests fail and is not an error; only a command that could not
// start, or a timeout, is.
func RunTests(ctx context.Context, dir string, cmd []string, parser string, timeout time.Duration) (TestRun, error) {
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(cctx, cmd[0], cmd[1:]...)
	c.Dir = dir
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	start := time.Now()
	err := c.Run()
	run := TestRun{Elapsed: time.Since(start), Output: tail(out.String(), 20000)}
	if cctx.Err() != nil {
		return run, cctx.Err()
	}
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return run, err
	}
	switch parser {
	case ParserExit:
		st := Pass
		if err != nil {
			st = Fail
		}
		run.Results = map[string]Status{SuiteTest: st}
	default:
		run.Results = ParseGoTestJSON(bytes.NewReader(out.Bytes()))
	}
	return run, nil
}

// ParseGoTestJSON reads `go test -json` output. Tests in a package that failed
// to build never emit events, so they are simply absent; callers treat absent
// as not passing.
func ParseGoTestJSON(r io.Reader) map[string]Status {
	type event struct {
		Action  string
		Package string
		Test    string
	}
	res := map[string]Status{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue // build errors and other non-JSON noise
		}
		var e event
		if json.Unmarshal(line, &e) != nil || e.Test == "" {
			continue
		}
		key := e.Package + "::" + e.Test
		switch e.Action {
		case "pass":
			res[key] = Pass
		case "fail":
			res[key] = Fail
		case "skip":
			res[key] = Skip
		}
	}
	return res
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "...[truncated]...\n" + s[len(s)-n:]
}

// IsTestFile decides which changed files belong to the hidden test patch.
// Go convention: *_test.go and anything under a testdata directory.
func IsTestFile(path string) bool {
	return strings.HasSuffix(path, "_test.go") ||
		strings.HasPrefix(path, "testdata/") || strings.Contains(path, "/testdata/")
}
