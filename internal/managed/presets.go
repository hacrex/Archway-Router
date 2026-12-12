package managed

// Preset is a starting point for the "Add provider" form. Only well-known,
// stable OpenAI-compatible base URLs are listed; model names and free-tier
// limits change often, so check each provider's own docs. The free-tier notes
// come from the awesome-free-llm-apis list (checked 2026-12).
type Preset struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	NeedKey bool   `json:"need_key"`
	// Note is one line about the provider's free tier, shown in the picker.
	Note string `json:"note,omitempty"`
}

var Presets = []Preset{
	{"groq", "Groq", "groq", "https://api.groq.com/openai/v1", true, "30 RPM, about 1,000 requests/day and 200K tokens/day on free models"},
	{"openrouter", "OpenRouter (:free models)", "openrouter", "https://openrouter.ai/api/v1", true, "50 requests/day on :free models, 20 RPM"},
	{"deepseek", "DeepSeek", "deepseek", "https://api.deepseek.com", true, "Paid, very cheap; no permanent free tier"},
	{"gemini", "Google Gemini (OpenAI-compatible)", "gemini", "https://generativelanguage.googleapis.com/v1beta/openai", true, "Free tier; free-tier prompts may train Google products"},
	{"zai", "Z AI / Zhipu GLM", "zai", "https://open.bigmodel.cn/api/paas/v4", true, "Permanent free Flash models (GLM-4.7-Flash and friends), 1 concurrent"},
	{"cerebras", "Cerebras", "cerebras", "https://api.cerebras.ai/v1", true, "Free tier, about 1M tokens/day at 30 RPM"},
	{"mistral", "Mistral (La Plateforme)", "mistral", "https://api.mistral.ai/v1", true, "Free experiment tier, phone verification, 1 request/second"},
	{"together", "Together AI", "together", "https://api.together.xyz/v1", true, "Free model endpoints plus a small starter credit"},
	{"nvidia", "NVIDIA NIM", "nvidia", "https://integrate.api.nvidia.com/v1", true, "Free credits for registered accounts, 40 RPM"},
	{"sambanova", "SambaNova", "sambanova", "https://api.sambanova.ai/v1", true, "Free tier with per-model RPM and tokens/day caps"},
	{"aionlabs", "Aion Labs", "aionlabs", "https://api.aionlabs.ai/v1", true, "Card check never charged, 15 RPM, 20K tokens/day, roleplay models"},
	{"axforge", "AxForge", "axforge", "https://api.axforge.ai/v1", true, "3M tokens every 30 days shared, EU hosted, card check"},
	{"gonka", "Gonka Broker", "gonka", "https://proxy.gonkabroker.com/v1", true, "About 1M tokens/month shared across open models"},
	{"kilo", "Kilo Code gateway", "kilo", "https://api.kilo.ai/api/gateway", true, "Free models at 200 requests/hour"},
	{"llm7", "LLM7.io", "llm7", "https://api.llm7.io/v1", true, "Free gateway, limits not published"},
	{"modelscope", "ModelScope", "modelscope", "https://api-inference.modelscope.cn/v1", true, "2,000 requests/day total, 500 per model/day"},
	{"ovh", "OVHcloud AI Endpoints", "ovh", "https://oai.endpoints.kepler.ai.cloud.ovh.net/v1", true, "Anonymous access at 2 RPM per model"},
	{"runcrate", "Runcrate", "runcrate", "https://api.runcrate.ai/v1", true, "Weekly allowance shared across models"},
	{"siliconflow", "SiliconFlow", "siliconflow", "https://api.siliconflow.cn/v1", true, "Some free models; signup needs mainland-China identity"},
	{"vaaya", "Vaaya", "vaaya", "https://vaaya.ai/api/llm/v1", true, "Free models at 30 RPM and 200K tokens/day"},
	{"inpherio", "Inpherio", "inpherio", "https://inpherio.co.uk/v1", true, "30 requests/hour, 100 requests/day shared"},
	{"ollama", "Ollama (local)", "ollama", "http://127.0.0.1:11434/v1", false, "Local, no limits but your own hardware"},
	{"custom", "Custom OpenAI-compatible", "", "", false, ""},
}
