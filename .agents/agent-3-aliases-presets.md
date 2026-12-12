# Agent 3: UI Alias Editing + Free LLM API Presets (P0-3 + enhancement)

## Mission Part A: Make aliases editable in the UI (currently config.json only)

### Scope
- `internal/config/config.go` — `Config.Aliases` already exists, validation via `path.Match`
- `internal/managed/managed.go` — add alias CRUD to `data/managed.json` (or separate `aliases.json`), with validation via `path.Match`
- `internal/admin/admin.go` — `GET/POST/DELETE /admin/api/aliases`
- `internal/admin/web/app.js` — alias editor in Combos page or dedicated page

### Acceptance criteria Part A
- Create/edit/delete aliases from the UI, persisted to `data/managed.json`
- Alias matching order: exact names first, then longest pattern
- Reload applies alias changes without restart

## Mission Part B: Add free LLM API presets from awesome-free-llm-apis

### Scope
- `internal/managed/presets.go` — add presets for providers from awesome-free-llm-apis that are OpenAI-compatible:
  - Groq (already present)
  - OpenRouter (already present)
  - DeepSeek (already present)
  - NVIDIA NIM (already present)
  - **New**: Google Gemini (`https://generativelanguage.googleapis.com/v1beta/openai`)
  - **New**: Z AI / Zhipu AI (`https://open.bigmodel.cn/api/paas/v4`)
  - **New**: AxForge (`https://api.axforge.ai/v1`)
  - **New**: Cloudflare Workers AI (needs account_id in URL - custom)
  - **New**: Gonka Broker (`https://proxy.gonkabroker.com/v1`)
  - **New**: Inpherio (`https://inpherio.co.uk/v1`)
  - **New**: Kilo Code (`https://api.kilo.ai/api/gateway`)
  - **New**: LLM7.io (`https://api.llm7.io/v1`)
  - **New**: ModelScope (`https://api-inference.modelscope.cn/v1`)
  - **New**: OVHcloud AI Endpoints (`https://oai.endpoints.kepler.ai.cloud.ovh.net/v1`)
  - **New**: Runcrate (`https://api.runcrate.ai/v1`)
  - **New**: SiliconFlow (`https://api.siliconflow.cn/v1`)
  - **New**: Vaaya (`https://vaaya.ai/api/llm/v1`)
  - **New**: Aion Labs (`https://api.aionlabs.ai/v1`)
  - **New**: Cohere (`https://api.cohere.com/v2` - NOT OpenAI-compatible, needs special handling)

### Acceptance criteria Part B
- Each preset has correct baseUrl, label, needKey flag
- Presets appear in the admin UI "Add provider" form
- Known free-tier limits documented in preset descriptions
