package pipeline

import "testing"

// A headline that only introduces what follows keeps the reason. Found by
// the multi-agent simulation: task failures showed "last failure:" with
// nothing after it in the events and the panel.
func TestFirstLineKeepsTheReason(t *testing.T) {
	cases := map[string]string{
		"all attempts failed; last failure:\n\nYour attempt changed nothing.\nmore": "all attempts failed; last failure: Your attempt changed nothing.",
		"plain error\ndetails":    "plain error",
		"single line":             "single line",
		"trailing colon:\n\n  \n": "trailing colon:",
	}
	for in, want := range cases {
		if got := firstLine(in); got != want {
			t.Errorf("firstLine(%q) = %q, want %q", in, got, want)
		}
	}
}
