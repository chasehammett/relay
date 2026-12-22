package models

// Model is an open-weight coding model relay knows how to serve. Memory
// figures are what the weights plus a working context need, rounded up;
// they are a planning guide, not a guarantee. Sources are in docs/MODELS.md.
type Model struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	License string `json:"license"`
	Notes   string `json:"notes"`
	// Tier ranks capability: higher is stronger. The planner gives the
	// strongest model that fits the "big" role and the cheapest the "small" one.
	Tier int `json:"tier"`

	// Ollama
	OllamaTag    string `json:"ollama_tag,omitempty"`
	OllamaMemGiB int    `json:"ollama_mem_gib,omitempty"` // RAM or VRAM

	// vLLM
	VLLMRepo    string   `json:"vllm_repo,omitempty"`
	VLLMArgs    []string `json:"vllm_args,omitempty"`
	VLLMMemGiB  int      `json:"vllm_mem_gib,omitempty"` // VRAM on one GPU
	ToolsParser string   `json:"tools_parser,omitempty"`
}

// Catalog lists the models relay sets up, weakest first. Every entry calls
// tools through the OpenAI-compatible API, which relay's workers need.
var Catalog = []Model{
	{ID: "qwen2.5-coder-7b", Name: "Qwen2.5-Coder 7B Instruct", License: "Apache-2.0", Tier: 1,
		Notes:     "Small and fast; fine for briefs and specs, weak at multi-file builds.",
		OllamaTag: "qwen2.5-coder:7b", OllamaMemGiB: 6,
		VLLMRepo: "Qwen/Qwen2.5-Coder-7B-Instruct", VLLMMemGiB: 20, ToolsParser: "hermes",
		VLLMArgs: []string{"--max-model-len", "32768"}},
	{ID: "devstral-24b", Name: "Devstral 24B", License: "Apache-2.0", Tier: 2,
		Notes:     "Built for agentic coding in a repository.",
		OllamaTag: "devstral:24b", OllamaMemGiB: 16},
	{ID: "gpt-oss-20b", Name: "gpt-oss 20B", License: "Apache-2.0", Tier: 2,
		Notes:     "Reasoning model with native MXFP4 weights; about 16 GB.",
		OllamaTag: "gpt-oss:20b", OllamaMemGiB: 16,
		VLLMRepo: "openai/gpt-oss-20b", VLLMMemGiB: 20, ToolsParser: "openai",
		VLLMArgs: []string{"--max-model-len", "32768"}},
	{ID: "qwen3-coder-30b", Name: "Qwen3-Coder 30B-A3B Instruct", License: "Apache-2.0", Tier: 3,
		Notes:     "Mixture of experts, 3.3B active: strong agentic coder that runs fast for its size.",
		OllamaTag: "qwen3-coder:30b", OllamaMemGiB: 22,
		VLLMRepo: "Qwen/Qwen3-Coder-30B-A3B-Instruct", VLLMMemGiB: 80, ToolsParser: "qwen3_coder",
		VLLMArgs: []string{"--max-model-len", "65536"}},
	{ID: "gpt-oss-120b", Name: "gpt-oss 120B", License: "Apache-2.0", Tier: 4,
		Notes:     "The strongest open model here; one 80 GB GPU.",
		OllamaTag: "gpt-oss:120b", OllamaMemGiB: 70,
		VLLMRepo: "openai/gpt-oss-120b", VLLMMemGiB: 80, ToolsParser: "openai",
		VLLMArgs: []string{"--max-model-len", "65536"}},
}

// Find returns a catalog entry by id.
func Find(id string) (Model, bool) {
	for _, m := range Catalog {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}
