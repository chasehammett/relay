package factory

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chasehammett/relay/internal/config"
	"github.com/chasehammett/relay/internal/redact"
)

// PublishResult is what a publish station found out.
type PublishResult struct {
	Passed  bool
	Summary string // for a failure, the failing jobs and their logs
	URL     string
}

// PublishFunc pushes an item, opens its change, waits for CI and merges
// when the station says so. say adds a line to the item's live log.
type PublishFunc func(ctx context.Context, it *Item, st config.Stage, say func(string)) (PublishResult, error)

// runPublishStage sends the item to the repository's host.
func (f *Foreman) runPublishStage(ctx context.Context, it *Item, st config.Stage) outcome {
	if f.Publish == nil {
		return outcome{result: "error", summary: "this line has no connection to GitHub or GitLab"}
	}
	timeout := time.Hour
	if st.TimeoutMinutes > 0 {
		timeout = time.Duration(st.TimeoutMinutes) * time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	say := func(s string) { f.Store.Log(it.ID, Activity{Stage: st.Name, Source: "publish", Text: s}) }
	r, err := f.Publish(cctx, it, st, say)
	r.Summary = redact.String(r.Summary)
	o := outcome{summary: r.Summary, artifact: strings.TrimSpace(r.URL+"\n\n"+r.Summary) + "\n"}
	switch {
	case ctx.Err() != nil:
		o.result, o.summary = "error", "canceled"
	case errors.Is(cctx.Err(), context.DeadlineExceeded):
		o.result, o.summary = "error", fmt.Sprintf("CI did not finish within %v", timeout)
	case err != nil:
		o.result, o.summary = "error", redact.String(err.Error())
	case r.Passed:
		o.result = "pass"
	default:
		o.result = "fail"
	}
	say(o.result + ": " + firstLine(o.summary))
	return o
}

var (
	percentRE = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)
	jestRE    = regexp.MustCompile(`^\s*All files\s*\|\s*(\d+(?:\.\d+)?)`)
)

// coverage reads the total from a coverage tool's output: go tool cover,
// pytest-cov, jest, vitest and cargo llvm-cov all print one.
func coverage(out string) (float64, bool) {
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if m := jestRE.FindStringSubmatch(l); m != nil {
			v, err := strconv.ParseFloat(m[1], 64)
			return v, err == nil
		}
		low := strings.ToLower(l)
		if !strings.HasPrefix(low, "total") && !strings.HasPrefix(low, "coverage") {
			continue
		}
		m := percentRE.FindAllStringSubmatch(l, -1)
		if len(m) == 0 {
			continue
		}
		pick := m[len(m)-1]
		if len(m) >= 3 { // llvm-cov: regions, functions, lines, branches
			pick = m[2]
		}
		v, err := strconv.ParseFloat(pick[1], 64)
		return v, err == nil
	}
	return 0, false
}

// judgeCoverage applies a gate's minimum to a command that succeeded.
func judgeCoverage(o *outcome, out string, least float64) {
	got, ok := coverage(out)
	switch {
	case !ok:
		o.result, o.summary = "error", "the command passed but printed no total coverage that relay can read"
	case got < least:
		o.result = "fail"
		o.summary = fmt.Sprintf("Test coverage is %.1f%%, under the %.1f%% this line asks for.\n\n- Add tests for the code this change adds or touches, starting with the parts the report shows as uncovered.\n- Test behaviour, not lines: do not add tests that assert nothing.\n\n%s", got, least, truncateTail(out, 4000))
	default:
		o.summary = fmt.Sprintf("coverage %.1f%% (minimum %.1f%%)", got, least)
	}
}
