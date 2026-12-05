package agent

// Error classification. relay's retry policy and circuit breaker need to know
// two things about a failed call:
//
//   - Retryable: could the same call succeed if tried again? A 429 or a 503
//     might; a 401, a 400 or a validation error will not, so retrying it only
//     wastes time.
//   - Transport: is this a failure of the endpoint or process rather than of
//     the task? Timeouts, 5xx, throttling, connection errors and crashes are.
//     An agent that ran fine but could not do the task (a CLI exiting 1) is
//     not. The breaker counts transport failures, so one hard task cannot take
//     a healthy agent out of the whole run.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go"
)

// HTTPError is a non-2xx response from an HTTP model API.
type HTTPError struct {
	Status     int
	URL        string
	Body       string
	RetryAfter time.Duration // from the Retry-After header, if any
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d from %s: %s", e.Status, e.URL, e.Body)
}

func newHTTPError(resp *http.Response, url, body string) *HTTPError {
	e := &HTTPError{Status: resp.StatusCode, URL: url, Body: Tail(body, 500)}
	if v := resp.Header.Get("Retry-After"); v != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs >= 0 {
			e.RetryAfter = time.Duration(secs) * time.Second
		} else if t, err := http.ParseTime(v); err == nil {
			e.RetryAfter = time.Until(t)
		}
	}
	return e
}

// ErrTimeout marks an agent call stopped by its own time limit.
var ErrTimeout = errors.New("agent timed out")

// ErrUnavailable marks an endpoint that could not be reached at all. Adapters
// and fault injectors wrap it; it counts as a transport failure.
var ErrUnavailable = errors.New("endpoint unavailable")

func retryableStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}

// Retryable reports whether trying the same call again could help.
// Unknown errors are retryable: that is the safe default for a failure relay
// cannot see into.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return retryableStatus(he.Status)
	}
	if bedrockKind(err) == "permanent" {
		return false
	}
	// A CLI agent that ran and exited non-zero gave its answer: it could not
	// do the task. Repeating the identical call is not the fix; the attempt
	// ladder retries it with the failure as feedback, and the fallback, if
	// any, gets a turn. A CLI killed by a signal is a crash and is retried.
	var xe *exec.ExitError
	if errors.As(err, &xe) {
		ws, ok := xe.Sys().(syscall.WaitStatus)
		return ok && ws.Signaled()
	}
	return true
}

// Transport reports whether err is a failure of the endpoint or process,
// as opposed to an agent that ran but did not manage the task.
func Transport(err error) bool {
	if err == nil {
		return false
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return retryableStatus(he.Status)
	}
	if errors.Is(err, ErrTimeout) || errors.Is(err, ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	var ee *exec.Error // the binary could not be started
	if errors.As(err, &ee) {
		return true
	}
	var xe *exec.ExitError // killed by a signal: a crash, not an answer
	if errors.As(err, &xe) {
		if ws, ok := xe.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return true
		}
		return false
	}
	return bedrockKind(err) == "transient"
}

// RetryAfter is how long the server asked us to wait, or 0.
func RetryAfter(err error) time.Duration {
	var he *HTTPError
	if errors.As(err, &he) && he.RetryAfter > 0 {
		return he.RetryAfter
	}
	return 0
}

// bedrockKind sorts Bedrock and other AWS API errors: "transient",
// "permanent", or "" when err is not one.
func bedrockKind(err error) string {
	var (
		throttle *types.ThrottlingException
		unavail  *types.ServiceUnavailableException
		internal *types.InternalServerException
		notReady *types.ModelNotReadyException
		timeout  *types.ModelTimeoutException
		denied   *types.AccessDeniedException
		invalid  *types.ValidationException
		notFound *types.ResourceNotFoundException
		quota    *types.ServiceQuotaExceededException
		apiErr   smithy.APIError
	)
	switch {
	case errors.As(err, &throttle), errors.As(err, &unavail), errors.As(err, &internal),
		errors.As(err, &notReady), errors.As(err, &timeout):
		return "transient"
	case errors.As(err, &denied), errors.As(err, &invalid), errors.As(err, &notFound), errors.As(err, &quota):
		return "permanent"
	case errors.As(err, &apiErr):
		if apiErr.ErrorFault() == smithy.FaultServer {
			return "transient"
		}
		return "permanent"
	}
	return ""
}
