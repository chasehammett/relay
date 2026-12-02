package config

import (
	"context"
	"fmt"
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

func TestFallbackValidation(t *testing.T) {
	base := `{"agents":{"a":{"type":"cli","command":["x"]},"b":{"type":"cli","command":["y"]}},
	"roles":{"planner":"a","worker":"a","verifier":"a"},"resilience":{"fallbacks":%s}}`
	for body, want := range map[string]string{
		`{"a":"b"}`:         "",
		`{"a":"zz"}`:        "unknown agent",
		`{"zz":"a"}`:        "unknown agent",
		`{"a":"b","b":"a"}`: "cycle",
		`{"a":"a"}`:         "cycle",
	} {
		_, err := Load(write(t, fmt.Sprintf(base, body)))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", body, err, want)
		}
	}
}

func TestResilienceDefaults(t *testing.T) {
	var r Resilience
	if r.Retries() != 2 || r.Backoff() != 2 || r.Threshold() != 3 {
		t.Fatalf("%d %v %d", r.Retries(), r.Backoff(), r.Threshold())
	}
	zero := 0
	r.CallRetries = &zero
	if r.Retries() != 0 {
		t.Fatal("explicit 0 must disable retries")
	}
}

func TestRelativeCommandsResolveAgainstConfigDir(t *testing.T) {
	p := write(t, `{"agents":{"a":{"type":"cli","command":["./agent.sh","{prompt}"]},"b":{"type":"cli","command":["claude","-p"]}},
		"roles":{"planner":"a","worker":"b","verifier":"a"}}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.Agents["a"].Command[0], filepath.Join(filepath.Dir(p), "agent.sh"); got != want {
		t.Errorf("relative command = %q, want %q", got, want)
	}
	if c.Agents["b"].Command[0] != "claude" {
		t.Error("commands on PATH must be left alone")
	}
}

func TestBuildRolesSharesAgentsAndWiresFallbacks(t *testing.T) {
	c, err := Load(write(t, `{"agents":{"strong":{"type":"cli","command":["claude","-p","{prompt}"]},"cheap":{"type":"cli","command":["x"]}},
		"roles":{"planner":"strong","worker":"cheap","escalation":"strong","verifier":"strong"},
		"resilience":{"fallbacks":{"cheap":"strong"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := BuildRoles(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if r.Planner != r.Verifier || r.Planner != r.Escalation || r.Worker.Name() != "cheap" {
		t.Fatal("one config entry must become one shared agent across roles")
	}
	if r.Fallbacks["cheap"] != r.Planner {
		t.Fatal("fallback must reuse the already-built agent")
	}
}
