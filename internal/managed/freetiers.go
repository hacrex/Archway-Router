package managed

// FreeTier is a provider's published free-tier limits, for the tracker page.
// Values are what each provider documents publicly; they change without
// notice, so the source link is part of the entry. Live usage next to these
// numbers comes from the router's own quota and rate-limit header tracking.
type FreeTier struct {
	Provider      string `json:"provider"`       // preset name to match ("" = no preset)
	Host          string `json:"host"`           // base URL host to match
	Label         string `json:"label"`          // display name
	Note          string `json:"note"`           // what the free tier includes
	DailyRequests string `json:"daily_requests"` // documented daily request limit, "" when unknown
	DailyTokens   string `json:"daily_tokens"`   // documented daily token limit, "" when unknown
	RPM           string `json:"rpm"`            // documented per-minute limit, "" when unknown
	Source        string `json:"source"`         // where these numbers come from
}

// FreeTiers lists the providers from the awesome-free-llm-apis list that have
// permanent free tiers with published limits. Checked 2026-12; re-check the
// source pages before relying on a number.
var FreeTiers = []FreeTier{
	{Provider: "groq", Host: "api.groq.com", Label: "Groq", Note: "Free tier on all listed models", DailyRequests: "~1,000 (model dependent)", DailyTokens: "~200,000 TPD (model dependent)", RPM: "30", Source: "https://console.groq.com/docs/rate-limits"},
	{Provider: "openrouter", Host: "openrouter.ai", Label: "OpenRouter :free models", Note: "50 requests/day (1,000 with $10 credit)", DailyRequests: "50 RPD", RPM: "20", Source: "https://openrouter.ai/docs/api-reference/limits"},
	{Provider: "gemini", Host: "generativelanguage.googleapis.com", Label: "Google Gemini", Note: "Free tier; prompts may be used to improve products", RPM: "10-15 (model dependent)", Source: "https://ai.google.dev/pricing"},
	{Provider: "zai", Host: "open.bigmodel.cn", Label: "Z AI (Zhipu)", Note: "Permanent free Flash models", RPM: "1 concurrent", Source: "https://docs.bigmodel.cn/cn/guide/start/free-model"},
	{Provider: "cerebras", Host: "api.cerebras.ai", Label: "Cerebras", Note: "Free tier with daily token cap", DailyRequests: "~1,000 RPD", DailyTokens: "~1M TPD", RPM: "30", Source: "https://www.cerebras.ai/inference"},
	{Provider: "mistral", Host: "api.mistral.ai", Label: "Mistral (La Plateforme)", Note: "Free experiment tier, needs phone verify", RPM: "1 RPS", Source: "https://docs.mistral.ai/deployment/laplateforme/tier/"},
	{Provider: "together", Host: "api.together.xyz", Label: "Together AI", Note: "Free models endpoint plus starter credit", RPM: "", Source: "https://docs.together.ai/docs/rate-limits"},
	{Provider: "nvidia", Host: "integrate.api.nvidia.com", Label: "NVIDIA NIM", Note: "Free credits for registered accounts", RPM: "40", Source: "https://docs.api.nvidia.com/"},
	{Provider: "sambanova", Host: "api.sambanova.ai", Label: "SambaNova", Note: "Free tier with RPM/TPD caps per model", RPM: "", Source: "https://docs.sambanova.ai/cloud/docs/get-started/rate-limits"},
	{Provider: "aionlabs", Host: "api.aionlabs.ai", Label: "Aion Labs", Note: "Card check, never charged; roleplay models", DailyRequests: "20K tokens/day", RPM: "15", Source: "https://www.aionlabs.ai/"},
	{Provider: "axforge", Host: "api.axforge.ai", Label: "AxForge", Note: "3M tokens every 30 days, shared, card check", DailyTokens: "3M/30d shared", Source: "https://axforge.ai/"},
	{Provider: "gonka", Host: "proxy.gonkabroker.com", Label: "Gonka Broker", Note: "About 1M tokens/month shared, varies by model", DailyTokens: "~1M/month shared", Source: "https://gonkabroker.com/"},
	{Provider: "kilo", Host: "api.kilo.ai", Label: "Kilo Code gateway", Note: "Free models at 200 requests/hour", DailyRequests: "200 req/hr", Source: "https://kilocode.ai/"},
	{Provider: "llm7", Host: "api.llm7.io", Label: "LLM7.io", Note: "Free gateway, limits not published", Source: "https://llm7.io/"},
	{Provider: "modelscope", Host: "api-inference.modelscope.cn", Label: "ModelScope", Note: "2,000 requests/day total, 500/model/day", DailyRequests: "2,000 RPD, 500/model", Source: "https://modelscope.cn/docs/model-service/API-Inference/intro"},
	{Provider: "ovh", Host: "oai.endpoints.kepler.ai.cloud.ovh.net", Label: "OVHcloud AI Endpoints", Note: "Anonymous access at 2 RPM per model", RPM: "2 (anonymous)", Source: "https://endpoints.ai.cloud.ovh.net/"},
	{Provider: "runcrate", Host: "api.runcrate.ai", Label: "Runcrate", Note: "Weekly allowance shared across models", Source: "https://runcrate.ai/"},
	{Provider: "siliconflow", Host: "api.siliconflow.cn", Label: "SiliconFlow", Note: "Free models; signup needs CN identity", Source: "https://siliconflow.cn/"},
	{Provider: "vaaya", Host: "vaaya.ai", Label: "Vaaya", Note: "Free models at 30 RPM and 200K tokens/day", DailyTokens: "200,000 TPD", RPM: "30", Source: "https://vaaya.ai/"},
	{Provider: "inpherio", Host: "inpherio.co.uk", Label: "Inpherio", Note: "30 requests/hour, 100 requests/day shared", DailyRequests: "100 RPD shared", RPM: "30/hour", Source: "https://inpherio.co.uk/"},
}
