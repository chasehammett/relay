// Package redact removes secret values from text before relay writes it to
// its ledger, trace, logs, report, or a retry prompt. Review finding: a token
// a worker printed to stderr landed in ledger.jsonl and trace.jsonl and was
// sent to the model in the next attempt's prompt.
//
// The secrets are the values of environment variables whose names look like
// credentials (KEY, TOKEN, SECRET, PASSWORD, ...), read once at start. Values
// shorter than 8 characters are ignored, so "1" or "true" is never masked.
package redact

import (
	"os"
	"sort"
	"strings"
	"sync"
)

var (
	once     sync.Once
	replacer *strings.Replacer
)

var secretName = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH", "SESSION", "PRIVATE"}

// Looks reports whether an environment variable name looks like a credential.
func Looks(name string) bool {
	u := strings.ToUpper(name)
	for _, s := range secretName {
		if strings.Contains(u, s) {
			return true
		}
	}
	return false
}

// Build makes the replacer for an environment (os.Environ format).
func Build(env []string) *strings.Replacer {
	var vals []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && Looks(k) && len(v) >= 8 {
			vals = append(vals, v)
		}
	}
	// Longest first, so a secret containing another is masked whole.
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	var pairs []string
	for _, v := range vals {
		pairs = append(pairs, v, "[REDACTED]")
	}
	return strings.NewReplacer(pairs...)
}

// String masks every known secret value in s.
func String(s string) string {
	once.Do(func() { replacer = Build(os.Environ()) })
	if s == "" {
		return s
	}
	return replacer.Replace(s)
}
