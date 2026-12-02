package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "relay.json")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSampleIsValid(t *testing.T) {
	c, err := Load(write(t, Sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.Roles.Worker != "ergo" || c.EscalationAttempts != 1 || len(c.Gates) != 2 {
		t.Fatalf("unexpected sample: %+v", c)
	}
}

func TestDefaults(t *testing.T) {
	c, err := Load(write(t, `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxAttempts != 3 || c.Parallel != 3 || c.MaxRounds != 2 || c.EscalationAttempts != 0 {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"roles.worker is required": `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","verifier":"a"}}`,
		"unknown agent \"nope\"":   `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"nope","verifier":"a"}}`,
		"need a command":           `{"agents":{"a":{"type":"cli"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"need model_id":            `{"agents":{"a":{"type":"bedrock"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"unknown type":             `{"agents":{"a":{"type":"http"}},"roles":{"planner":"a","worker":"a","verifier":"a"}}`,
		"roles.escalation refers":  `{"agents":{"a":{"type":"cli","command":["x"]}},"roles":{"planner":"a","worker":"a","verifier":"a","escalation":"b"}}`,
		"invalid character":        `{nope`,
	}
	for want, body := range cases {
		if _, err := Load(write(t, body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want error containing %q, got %v", want, err)
		}
	}
}
