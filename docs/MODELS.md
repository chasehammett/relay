# Open-weight model catalog

`relay setup` picks from these models (`Catalog` in `internal/models/catalog.go`). Every one calls tools through the OpenAI-compatible API, which relay's workers need, and every one is Apache-2.0. Memory figures are what the weights need plus room to work, rounded up. They are for planning, not guarantees: context length, quantization and the server version all move them.

| id | Ollama tag | Ollama memory | vLLM repo | vLLM VRAM | vLLM tool parser |
| --- | --- | --- | --- | --- | --- |
| `qwen2.5-coder-7b` | `qwen2.5-coder:7b` | 6 GB | `Qwen/Qwen2.5-Coder-7B-Instruct` | 20 GB | `hermes` |
| `devstral-24b` | `devstral:24b` | 16 GB | – | – | – |
| `gpt-oss-20b` | `gpt-oss:20b` | 16 GB | `openai/gpt-oss-20b` | 20 GB | `openai` |
| `qwen3-coder-30b` | `qwen3-coder:30b` | 22 GB | `Qwen/Qwen3-Coder-30B-A3B-Instruct` | 80 GB | `qwen3_coder` |
| `gpt-oss-120b` | `gpt-oss:120b` | 70 GB | `openai/gpt-oss-120b` | 80 GB | `openai` |

## Where the figures come from

Checked in December 2026.

- **qwen3-coder:30b.** Ollama's library page lists it at 19 GB, Q4_K_M, with 30.5B total and 3.3B active parameters: https://ollama.com/library/qwen3-coder. relay plans 22 GB to leave room for context.
- **Qwen3-Coder in vLLM.** Tool calling uses `--enable-auto-tool-choice --tool-call-parser qwen3_coder`: https://docs.vllm.ai/projects/recipes/en/stable/Qwen/Qwen3-Coder-480B-A35B.html. The BF16 weights of the 30B-A3B model need about 61.5 GB: https://llmrun.dev/model/qwen-qwen3-coder-30b-a3b-instruct. relay therefore plans one 80 GB GPU for vLLM, and Ollama's 4-bit build for smaller cards.
- **gpt-oss-20b in vLLM.** Needs about 16 GB of VRAM: https://developers.openai.com/cookbook/articles/gpt-oss/run-vllm. Tools use `--tool-call-parser openai --enable-auto-tool-choice`: https://recipes.vllm.ai/openai/gpt-oss-20b.
- **gpt-oss-120b.** Fits on a single 80 GB GPU: https://docs.vllm.ai/projects/recipes/en/latest/OpenAI/GPT-OSS.html.
- **devstral:24b and gpt-oss:20b on Ollama.** devstral is about 14 GB and gpt-oss:20b runs in 16 GB: https://www.morphllm.com/best-ollama-models.
- **Ollama concurrency.** `OLLAMA_NUM_PARALLEL` is how many requests one loaded model serves at once. The default is 1, so a second request waits for the first: https://www.ssdnodes.com/learn/ollama-num-parallel-and-max-queue. This is why relay writes `.relay/serve/ollama.env` and sets `max_concurrency` to match.
- **vLLM prefix caching.** vLLM caches the KV blocks of a prompt's prefix and reuses them for any request that starts the same way: https://docs.vllm.ai/en/latest/design/prefix_caching/. relay puts each station's fixed text first so its prompts share that prefix.

## Adding a model

Add an entry to `Catalog` with its Ollama tag and memory, and its vLLM repo, VRAM and tool parser where vLLM supports it. `Tier` ranks strength: the strongest model that fits becomes `local-big`. `TestChooseVLLMOnTwoGPUs` and `TestChooseOllamaOnALaptop` show how the planner uses the fields.
