package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

func TestClassification(t *testing.T) {
	exit1 := exec.Command("sh", "-c", "exit 1").Run()
	killed := exec.Command("sh", "-c", "kill -SEGV $$").Run()
	for _, tc := range []struct {
		name                 string
		err                  error
		retryable, transport bool
	}{
		{"429", &HTTPError{Status: 429}, true, true},
		{"503", fmt.Errorf("wrapped: %w", &HTTPError{Status: 503}), true, true},
		{"408", &HTTPError{Status: 408}, true, true},
		{"401", &HTTPError{Status: 401}, false, false},
		{"400", &HTTPError{Status: 400}, false, false},
		{"bedrock throttling", &types.ThrottlingException{}, true, true},
		{"bedrock access denied", &types.AccessDeniedException{}, false, false},
		{"bedrock validation", &types.ValidationException{}, false, false},
		{"timeout", fmt.Errorf("agent x: %w", ErrTimeout), true, true},
		{"unavailable", fmt.Errorf("x: %w", ErrUnavailable), true, true},
		{"cli exit 1", exit1, false, false},
		{"cli crash", killed, true, true},
		{"binary missing", exec.Command("relay-no-such-binary").Run(), true, true},
		{"cancelled", context.Canceled, false, false},
		{"unknown", errors.New("something odd"), true, false},
	} {
		if got := Retryable(tc.err); got != tc.retryable {
			t.Errorf("%s: Retryable=%v, want %v (%v)", tc.name, got, tc.retryable, tc.err)
		}
		if got := Transport(tc.err); got != tc.transport {
			t.Errorf("%s: Transport=%v, want %v (%v)", tc.name, got, tc.transport, tc.err)
		}
	}
}

func TestOpenAIReadsRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	o := &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1", ModelID: "m"}
	_, err := o.Run(context.Background(), Request{Dir: t.TempDir()})
	if RetryAfter(err) != 7*time.Second || !Transport(err) {
		t.Fatalf("want a 7s Retry-After on a transport error, got %v (%v)", RetryAfter(err), err)
	}
}

// Review: timeout_minutes was ignored for API agents; a worker set to one
// minute hung for 200 s. Timed bounds the whole call.
func TestTimedStopsHungAPIAgent(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(hang)
	a := Timed{Agent: &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1", ModelID: "m"}, D: 300 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.Run(ctx, Request{Dir: t.TempDir()})
		done <- err
	}()
	var err error
	select {
	case err = <-done:
	case <-time.After(3 * time.Second):
		cancel()
		<-done
		t.Fatal("still running 3s into a call limited to 300ms")
	}
	if !errors.Is(err, ErrTimeout) || !Transport(err) || !strings.Contains(err.Error(), "gpt") {
		t.Fatalf("want a timeout error naming the agent, got %v", err)
	}
}

// Review: the budget was only checked between calls, so one 10-turn tool loop
// spent $50 on a $1 budget. Spend stops the loop after the turn that crosses it.
func TestOpenAISpendStopsToolLoop(t *testing.T) {
	f := &fakeOpenAI{replies: []string{toolReply("c", "list_files", `{}`)}}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	stop := errors.New("over budget")
	o := &OpenAI{ID: "gpt", BaseURL: srv.URL + "/v1", ModelID: "m", PriceInMTok: 1000, PriceOutMTok: 1000}
	res, err := o.Run(context.Background(), Request{Dir: t.TempDir(), Spend: func(c float64) error {
		if c >= 2 {
			return stop
		}
		return nil
	}})
	if !errors.Is(err, stop) || len(f.requests) != 2 || res.CostUSD < 2 {
		t.Fatalf("want stop after the second turn ($1.10 each): err=%v requests=%d cost=%.2f", err, len(f.requests), res.CostUSD)
	}
}

func TestCLITimeoutIsReported(t *testing.T) {
	c := &CLI{ID: "slow", Command: []string{"sleep", "10"}, Timeout: 200 * time.Millisecond}
	_, err := c.Run(context.Background(), Request{Dir: t.TempDir()})
	if !errors.Is(err, ErrTimeout) || !Transport(err) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
}
