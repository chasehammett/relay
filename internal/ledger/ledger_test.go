package ledger

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLedgerConcurrentWritesAndSummary(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ledger.jsonl")
	l, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			l.Add(Entry{Role: "worker", Agent: "ergo", InTokens: 1000, OutTokens: 100, CostUSD: 0.01, OK: i%2 == 0})
		}(i)
	}
	wg.Wait()
	l.Add(Entry{Role: "planner", Agent: "claude", OK: true})
	l.Close()

	if got := l.Total(); got < 0.4999 || got > 0.5001 {
		t.Fatalf("total %v", got)
	}
	f, _ := os.Open(p)
	defer f.Close()
	n := 0
	for sc := bufio.NewScanner(f); sc.Scan(); n++ {
	}
	if n != 51 {
		t.Fatalf("%d lines on disk", n)
	}
	s := l.Summary()
	if !strings.Contains(s, "ergo (worker)") || !strings.Contains(s, "calls 50 ") || !strings.Contains(s, "ok 25 ") {
		t.Fatalf("summary:\n%s", s)
	}
}
