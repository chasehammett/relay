package models

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/chasehammett/relay/internal/config"
)

// Backends.
const (
	VLLM   = "vllm"
	Ollama = "ollama"
)

// Server is one model server relay will talk to.
type Server struct {
	Agent   string `json:"agent"` // the relay agent name
	Model   Model  `json:"model"`
	Port    int    `json:"port"`
	GPU     int    `json:"gpu"`     // vLLM: device index; -1 for Ollama
	Slots   int    `json:"slots"`   // requests the server works on at once
	Context int    `json:"context"` // context window the server is set to, in tokens
	BaseURL string `json:"base_url"`
}

// Plan is what relay setup will write.
type Plan struct {
	Backend  string                      `json:"backend"`
	Servers  []Server                    `json:"servers"`
	Small    string                      `json:"small"` // agent for cheap stations and first builds
	Big      string                      `json:"big"`   // agent for reviews and reworks
	Agents   map[string]config.AgentSpec `json:"agents"`
	Files    map[string]string           `json:"files"`    // path under the repo -> content
	Commands []string                    `json:"commands"` // what to run to start serving
	Notes    []string                    `json:"notes,omitempty"`
}

// Options steer the planner; zero values mean "decide for me".
type Options struct {
	Backend string // vllm, ollama, or "" (auto)
	Small   string // catalog ids
	Big     string
	Host    string // where the servers are reached; default localhost
}

// Choose picks the backend and models for hw and returns the plan.
func Choose(hw Hardware, o Options) (Plan, error) {
	backend := o.Backend
	if backend == "" {
		backend = Ollama
		if len(hw.GPUs) > 0 && hw.Docker {
			backend = VLLM
		}
	}
	if backend != VLLM && backend != Ollama {
		return Plan{}, fmt.Errorf("backend %q is not vllm or ollama", backend)
	}
	host := o.Host
	if host == "" {
		host = "localhost"
	}
	p := Plan{Backend: backend, Agents: map[string]config.AgentSpec{}, Files: map[string]string{}}
	switch backend {
	case VLLM:
		if len(hw.GPUs) == 0 {
			p.Notes = append(p.Notes, "No NVIDIA GPU was found here, so this plan assumes an 80 GB GPU on the box you will run it on; pick models for a smaller card with -big and -small.")
		}
		if err := p.planVLLM(hw, o, host); err != nil {
			return Plan{}, err
		}
	case Ollama:
		if err := p.planOllama(hw, o, host); err != nil {
			return Plan{}, err
		}
	}
	if host != "localhost" && host != "127.0.0.1" {
		p.Notes = append(p.Notes, fmt.Sprintf("The servers listen on 127.0.0.1 of the GPU box and have no authentication. Reach %s over an SSH tunnel (ssh -L) or a private network; never open these ports to the internet.", host))
	}
	for _, s := range p.Servers {
		p.Agents[s.Agent] = config.AgentSpec{Type: "openai", BaseURL: s.BaseURL, ModelID: modelName(backend, s.Model),
			Provider: backend, MaxConcurrency: s.Slots, MaxTurns: 60, MaxTokens: 8192, TimeoutMinutes: 45,
			ContextTokens: s.Context}
	}
	return p, nil
}

func modelName(backend string, m Model) string {
	if backend == Ollama {
		return m.OllamaTag
	}
	return m.ID // vLLM serves under --served-model-name
}

// fits returns catalog models that run in mem GiB on the backend, weakest first.
func fits(backend string, mem int) []Model {
	var out []Model
	for _, m := range Catalog {
		need := m.OllamaMemGiB
		if backend == VLLM {
			if m.VLLMRepo == "" {
				continue
			}
			need = m.VLLMMemGiB
		} else if m.OllamaTag == "" {
			continue
		}
		if need > 0 && need <= mem {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Tier < out[j].Tier })
	return out
}

// pick resolves an explicit id or chooses the strongest (big) or cheapest
// (small) model that fits.
func pick(backend, id string, fit []Model, strongest bool) (Model, error) {
	if id != "" {
		m, ok := Find(id)
		if !ok {
			return Model{}, fmt.Errorf("unknown model %q; see relay setup -list", id)
		}
		if backend == VLLM && m.VLLMRepo == "" {
			return Model{}, fmt.Errorf("%s has no vLLM recipe here; use -backend ollama", id)
		}
		if backend == Ollama && m.OllamaTag == "" {
			return Model{}, fmt.Errorf("%s has no Ollama tag; use -backend vllm", id)
		}
		return m, nil
	}
	if len(fit) == 0 {
		return Model{}, errors.New("no model in the catalog fits this machine's memory")
	}
	if strongest {
		return fit[len(fit)-1], nil
	}
	return fit[0], nil
}

func (p *Plan) planVLLM(hw Hardware, o Options, host string) error {
	gpus := hw.GPUs
	if len(gpus) == 0 {
		gpus = []GPU{{Name: "assumed", MemGiB: 80}}
	}
	big, err := pick(VLLM, o.Big, fits(VLLM, gpus[0].MemGiB), true)
	if err != nil {
		return err
	}
	p.Servers = append(p.Servers, Server{Agent: "local-big", Model: big, Port: 8000, GPU: 0, Slots: 16,
		Context: vllmContext(big), BaseURL: fmt.Sprintf("http://%s:8000/v1", host)})
	p.Small, p.Big = "local-big", "local-big"
	if len(gpus) > 1 {
		small, err := pick(VLLM, o.Small, fits(VLLM, gpus[1].MemGiB), false)
		if err != nil {
			return err
		}
		p.Servers = append(p.Servers, Server{Agent: "local-small", Model: small, Port: 8001, GPU: 1, Slots: 16,
			Context: vllmContext(small), BaseURL: fmt.Sprintf("http://%s:8001/v1", host)})
		p.Small = "local-small"
	} else {
		p.Notes = append(p.Notes, "One GPU: one vLLM server takes every station. The cascade still helps if you add a stronger API agent as its last entry.")
	}
	p.Files[".relay/serve/compose.yaml"] = vllmCompose(p.Servers)
	p.Commands = []string{"docker compose -f .relay/serve/compose.yaml up -d",
		"docker compose -f .relay/serve/compose.yaml logs -f   # first start downloads the weights"}
	if strings.Contains(strings.Join(modelRepos(p.Servers), " "), "Qwen/") {
		p.Notes = append(p.Notes, "Gated or large downloads go faster with HF_TOKEN set in your shell; compose passes it through.")
	}
	return nil
}

func modelRepos(ss []Server) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Model.VLLMRepo)
	}
	return out
}

func (p *Plan) planOllama(hw Hardware, o Options, host string) error {
	mem := hw.RAMGiB
	if v := hw.VRAM(); v > 0 && !hw.AppleSilicon {
		mem = v // on a discrete GPU, the model should fit in VRAM
	}
	fit := fits(Ollama, mem)
	big, err := pick(Ollama, o.Big, fit, true)
	if err != nil {
		return err
	}
	slots, ctxLen := 4, 32768
	if mem < 24 {
		slots, ctxLen = 2, 16384
	}
	base := fmt.Sprintf("http://%s:11434/v1", host)
	p.Servers = append(p.Servers, Server{Agent: "local-big", Model: big, Port: 11434, GPU: -1, Slots: slots, Context: ctxLen, BaseURL: base})
	p.Small, p.Big = "local-big", "local-big"
	small, err := pick(Ollama, o.Small, fit, false)
	if err == nil && small.ID != big.ID && small.OllamaMemGiB+big.OllamaMemGiB <= mem {
		p.Servers = append(p.Servers, Server{Agent: "local-small", Model: small, Port: 11434, GPU: -1, Slots: slots, Context: ctxLen, BaseURL: base})
		p.Small = "local-small"
	} else if o.Small != "" && err == nil && small.ID != big.ID {
		p.Notes = append(p.Notes, fmt.Sprintf("%s and %s do not both fit in %d GiB, so one model takes every station.", small.Name, big.Name, mem))
	}
	p.Files[".relay/serve/ollama.env"] = fmt.Sprintf(
		"# Ollama runs one request per model at a time unless told otherwise.\nOLLAMA_NUM_PARALLEL=%d\nOLLAMA_MAX_LOADED_MODELS=%d\nOLLAMA_KEEP_ALIVE=30m\n"+
			"# Below 24 GiB of VRAM Ollama defaults to a 4K context and silently cuts longer prompts.\nOLLAMA_CONTEXT_LENGTH=%d\n",
		slots, len(p.Servers), ctxLen)
	start := fmt.Sprintf("OLLAMA_NUM_PARALLEL=%d OLLAMA_MAX_LOADED_MODELS=%d OLLAMA_CONTEXT_LENGTH=%d ollama serve   # or set these in the Ollama service", slots, len(p.Servers), ctxLen)
	p.Commands = append(p.Commands, start)
	for _, s := range p.Servers {
		p.Commands = append(p.Commands, "ollama pull "+s.Model.OllamaTag)
	}
	if !hw.Ollama {
		p.Notes = append(p.Notes, "Ollama is not installed here: https://ollama.com/download")
	}
	return nil
}

// vllmCompose writes one service per server. Prefix caching is on by
// default in current vLLM; it is set explicitly so the intent is visible.
func vllmCompose(ss []Server) string {
	var b strings.Builder
	b.WriteString("# Written by relay setup. One vLLM server per model.\n")
	b.WriteString("# Continuous batching and prefix caching let relay's parallel workers\n")
	b.WriteString("# share each GPU; relay caps requests per server at max_concurrency.\nservices:\n")
	for _, s := range ss {
		svc := strings.ReplaceAll(s.Agent, "_", "-")
		fmt.Fprintf(&b, "  %s:\n    image: vllm/vllm-openai:latest\n    restart: unless-stopped\n    ipc: host\n", svc)
		fmt.Fprintf(&b, "    ports: [\"127.0.0.1:%d:8000\"]\n", s.Port)
		b.WriteString("    environment:\n      - HF_TOKEN\n")
		b.WriteString("    volumes:\n      - ~/.cache/huggingface:/root/.cache/huggingface\n")
		fmt.Fprintf(&b, "    deploy:\n      resources:\n        reservations:\n          devices:\n            - driver: nvidia\n              device_ids: [\"%d\"]\n              capabilities: [gpu]\n", s.GPU)
		args := []string{s.Model.VLLMRepo, "--served-model-name", s.Model.ID,
			"--enable-prefix-caching", "--max-num-seqs", fmt.Sprint(s.Slots),
			"--enable-auto-tool-choice", "--tool-call-parser", s.Model.ToolsParser}
		args = append(args, s.Model.VLLMArgs...)
		b.WriteString("    command:\n")
		for _, a := range args {
			fmt.Fprintf(&b, "      - %q\n", a)
		}
	}
	return b.String()
}

// vllmContext is the window a vLLM server is started with: its
// --max-model-len, or 32768 when the recipe does not set one.
func vllmContext(m Model) int {
	for i, a := range m.VLLMArgs {
		if a == "--max-model-len" && i+1 < len(m.VLLMArgs) {
			var n int
			if _, err := fmt.Sscanf(m.VLLMArgs[i+1], "%d", &n); err == nil && n > 0 {
				return n
			}
		}
	}
	return 32768
}
