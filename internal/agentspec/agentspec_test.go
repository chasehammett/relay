package agentspec

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func sampleConfig(t *testing.T) *config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "relay.json")
	if err := os.WriteFile(p, []byte(config.Sample), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Every $component_ref must resolve and every edge must join real nodes,
// using branches those nodes declare.
func TestExportIsWellFormed(t *testing.T) {
	doc, err := Export(sampleConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	refs := d["$referenced_components"].(map[string]any)
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if id, ok := v["$component_ref"].(string); ok {
				if _, ok := refs[id]; !ok {
					t.Errorf("dangling reference %s", id)
				}
			}
			for _, x := range v {
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(d)

	branches := map[string][]string{}
	for id, c := range refs {
		if bs, ok := c.(map[string]any)["branches"].([]any); ok {
			for _, b := range bs {
				branches[id] = append(branches[id], b.(string))
			}
		}
	}
	for _, e := range d["control_flow_connections"].([]any) {
		e := e.(map[string]any)
		from := e["from_node"].(map[string]any)["$component_ref"].(string)
		br, _ := e["from_branch"].(string)
		if br == "" {
			br = "next"
		}
		found := false
		for _, b := range branches[from] {
			found = found || b == br
		}
		if !found {
			t.Errorf("edge %s uses branch %q that %s does not declare (%v)", e["name"], br, from, branches[from])
		}
	}

	names, _ := NodeNames(doc)
	want := []string{"start", "plan", "implement", "run_gates", "gates_ok", "verify", "verdict_ok", "end", "escalate"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("nodes %v", names)
	}
}

func TestExportIsDeterministic(t *testing.T) {
	c := sampleConfig(t)
	a, _ := Export(c)
	b, _ := Export(c)
	if string(a) != string(b) {
		t.Fatal("same config produced different documents")
	}
}

func TestNoEscalationLoopsBackToWorker(t *testing.T) {
	c := sampleConfig(t)
	c.Roles.Escalation = ""
	c.EscalationAttempts = 0
	doc, _ := Export(c)
	if strings.Contains(string(doc), `"node-escalate"`) {
		t.Fatal("escalate node exported with no escalation agent")
	}
	if !strings.Contains(string(doc), `"node-gates_ok[default]->node-implement"`) {
		t.Fatal("missing gates_ok default edge to implement")
	}
}

func TestRetryPolicyMapsResilience(t *testing.T) {
	three := 3
	p := retryPolicy(config.Resilience{CallRetries: &three, BackoffSeconds: 1.5})
	if p["max_attempts"] != 4 || p["initial_retry_delay"] != 1.5 || p["max_retry_delay"] != 6.0 {
		t.Fatalf("%v", p)
	}
}

// The independent check: Oracle's own Agent Spec SDK must load the export.
// Skipped when pyagentspec is not installed; CI installs it.
func TestOracleSDKLoadsExport(t *testing.T) {
	if exec.Command("python3", "-c", "import pyagentspec").Run() != nil {
		t.Skip("pyagentspec not installed (pip install pyagentspec)")
	}
	doc, err := Export(sampleConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(file), "..", "..", "scripts", "validate_agentspec.py")
	cmd := exec.Command("python3", script)
	cmd.Stdin = strings.NewReader(string(doc))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), `"ok": true`) {
		t.Fatalf("pyagentspec rejected the export: %v\n%s", err, out)
	}
}

// Every example config must export to a document Oracle's SDK accepts.
func TestExampleConfigsExport(t *testing.T) {
	if exec.Command("python3", "-c", "import pyagentspec").Run() != nil {
		t.Skip("pyagentspec not installed (pip install pyagentspec)")
	}
	paths, _ := filepath.Glob(filepath.Join("..", "..", "examples", "configs", "*.json"))
	_, file, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(file), "..", "..", "scripts", "validate_agentspec.py")
	for _, p := range paths {
		c, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Export(c)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("python3", script)
		cmd.Stdin = strings.NewReader(string(doc))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s rejected by pyagentspec: %v\n%s", p, err, out)
		}
	}
}
