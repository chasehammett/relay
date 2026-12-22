package models

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chasehammett/relay/internal/config"
)

func fakeRunner(outputs map[string]string) Runner {
	return func(_ context.Context, name string, args ...string) (string, error) {
		if out, ok := outputs[name]; ok {
			return out, nil
		}
		return "", errors.New("not found")
	}
}

func TestDetectReadsNvidiaSMI(t *testing.T) {
	hw := Detect(context.Background(), fakeRunner(map[string]string{
		"nvidia-smi": "NVIDIA GeForce RTX 4090, 24564\nNVIDIA A100-SXM4-80GB, 81920\n",
		"docker":     "27.1.1",
	}))
	if len(hw.GPUs) != 2 || hw.GPUs[0].MemGiB != 24 || hw.GPUs[1].MemGiB != 80 || !hw.Docker || hw.Ollama {
		t.Fatalf("%+v", hw)
	}
	if hw.VRAM() != 80 {
		t.Errorf("VRAM = %d", hw.VRAM())
	}
	if parseMeminfo("MemTotal:       65843212 kB\nMemFree: 1 kB") != 63 {
		t.Error("meminfo")
	}
}

func TestChooseVLLMOnTwoGPUs(t *testing.T) {
	hw := Hardware{GPUs: []GPU{{"A100", 80}, {"RTX 4090", 24}}, Docker: true, RAMGiB: 128}
	p, err := Choose(hw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Backend != VLLM || len(p.Servers) != 2 || p.Big != "local-big" || p.Small != "local-small" {
		t.Fatalf("%+v", p)
	}
	if p.Servers[0].Model.Tier < p.Servers[1].Model.Tier {
		t.Error("the big server should get the stronger model")
	}
	c := p.Files[".relay/serve/compose.yaml"]
	for _, want := range []string{"--enable-prefix-caching", `device_ids: ["1"]`, "127.0.0.1:8001:8000", "--tool-call-parser", "--max-num-seqs"} {
		if !strings.Contains(c, want) {
			t.Errorf("compose lacks %s:\n%s", want, c)
		}
	}
	if p.Agents["local-big"].ContextTokens != vllmContext(p.Servers[0].Model) {
		t.Error("the agent's context should match --max-model-len")
	}
	a := p.Agents["local-small"]
	if a.Type != "openai" || a.BaseURL != "http://localhost:8001/v1" || a.MaxConcurrency != 16 || a.ModelID != p.Servers[1].Model.ID {
		t.Errorf("agent %+v", a)
	}
}

func TestChooseOllamaOnALaptop(t *testing.T) {
	hw := Hardware{OS: "darwin", Arch: "arm64", AppleSilicon: true, RAMGiB: 32, Ollama: true}
	p, err := Choose(hw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Backend != Ollama {
		t.Fatalf("backend %s", p.Backend)
	}
	for _, s := range p.Servers {
		if s.Model.OllamaMemGiB > 32 || s.Slots != 4 {
			t.Errorf("%+v", s)
		}
	}
	if env := p.Files[".relay/serve/ollama.env"]; !strings.Contains(env, "OLLAMA_NUM_PARALLEL=4") || !strings.Contains(env, "OLLAMA_CONTEXT_LENGTH=32768") {
		t.Errorf("the env file should raise Ollama's parallel slots and context:\n%s", env)
	}
	if p.Agents[p.Big].ContextTokens != 32768 {
		t.Errorf("the agent's context should match the server's: %d", p.Agents[p.Big].ContextTokens)
	}
	if len(p.Commands) < 2 || !strings.HasPrefix(p.Commands[1], "ollama pull ") {
		t.Errorf("commands %v", p.Commands)
	}
}

func TestChooseRejectsWhatDoesNotFit(t *testing.T) {
	if _, err := Choose(Hardware{RAMGiB: 2}, Options{}); err == nil {
		t.Error("2 GiB fits nothing")
	}
	if _, err := Choose(Hardware{RAMGiB: 64}, Options{Backend: VLLM, Big: "devstral-24b"}); err == nil {
		t.Error("devstral has no vLLM recipe here")
	}
	if _, err := Choose(Hardware{RAMGiB: 64}, Options{Big: "nope"}); err == nil {
		t.Error("unknown model")
	}
	p, err := Choose(Hardware{}, Options{Backend: VLLM, Big: "gpt-oss-20b", Host: "10.0.0.5"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Agents["local-big"].BaseURL != "http://10.0.0.5:8000/v1" || !strings.Contains(strings.Join(p.Notes, " "), "SSH tunnel") {
		t.Errorf("remote host plan: %+v", p)
	}
}

// Apply merges agents into an existing config without losing anything, and
// adds a blueprint only when there is none.
func TestApplyMergesConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "relay.json")
	os.WriteFile(cfgPath, []byte(`{"agents":{"claude":{"type":"cli","command":["claude","-p"]}},
		"roles":{"planner":"claude","worker":"claude","verifier":"claude"},"gates":[],"budget_usd":5,"x_custom":{"keep":true}}`), 0o644)
	p, err := Choose(Hardware{RAMGiB: 64}, Options{Backend: Ollama})
	if err != nil {
		t.Fatal(err)
	}
	bp := func(small, big string) config.Factory {
		return config.Factory{Stages: []config.Stage{{Name: "spec", Kind: "agent", Agent: small}, {Name: "review", Kind: "agent", Agent: big}}}
	}
	wrote, err := Apply(p, dir, cfgPath, bp, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrote) != 2 {
		t.Errorf("wrote %v", wrote)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Agents["claude"]; !ok || cfg.Agents[p.Big].MaxConcurrency == 0 || cfg.BudgetUSD != 5 {
		t.Errorf("merge lost something: %+v", cfg)
	}
	if cfg.Roles.Worker != "claude" {
		t.Error("existing roles must be kept")
	}
	if cfg.Factory == nil || cfg.Factory.Stages[0].Agent != p.Small {
		t.Errorf("factory %+v", cfg.Factory)
	}
	var raw map[string]json.RawMessage
	b, _ := os.ReadFile(cfgPath)
	json.Unmarshal(b, &raw)
	if string(raw["x_custom"]) == "" {
		t.Error("unknown keys must survive")
	}
	// A second apply keeps the blueprint the operator may have edited.
	cfg.Factory.Stages[0].Name = "edited"
	raw["factory"], _ = json.Marshal(cfg.Factory)
	b, _ = MarshalConfig(raw)
	os.WriteFile(cfgPath, b, 0o644)
	if _, err := Apply(p, dir, cfgPath, bp, false); err != nil {
		t.Fatal(err)
	}
	// A different agent under the same name is not overwritten by accident.
	other, _ := Choose(Hardware{RAMGiB: 64}, Options{Backend: Ollama, Host: "gpu-box"})
	if _, err := Apply(other, dir, cfgPath, bp, false); err == nil || !strings.Contains(err.Error(), "-replace") {
		t.Errorf("want a name clash error, got %v", err)
	}
	if _, err := Apply(other, dir, cfgPath, bp, true); err != nil {
		t.Errorf("replace: %v", err)
	}
	cfg, _ = config.Load(cfgPath)
	if cfg.Factory.Stages[0].Name != "edited" {
		t.Error("Apply must not overwrite an existing blueprint")
	}
}
