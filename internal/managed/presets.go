package managed

// Preset is a starting point for the "Add provider" form. Only well-known,
// stable OpenAI-compatible base URLs are listed; model names and free-tier
// limits change often, so check each provider's own docs.
type Preset struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Name    string `json:"name"`
	BaseURL string `json:"base_url"`
	NeedKey bool   `json:"need_key"`
}

var Presets = []Preset{
	{"groq", "Groq", "groq", "https://api.groq.com/openai/v1", true},
	{"openrouter", "OpenRouter", "openrouter", "https://openrouter.ai/api/v1", true},
	{"deepseek", "DeepSeek", "deepseek", "https://api.deepseek.com", true},
	{"gemini", "Google Gemini (OpenAI-compatible)", "gemini", "https://generativelanguage.googleapis.com/v1beta/openai", true},
	{"cerebras", "Cerebras", "cerebras", "https://api.cerebras.ai/v1", true},
	{"mistral", "Mistral", "mistral", "https://api.mistral.ai/v1", true},
	{"together", "Together AI", "together", "https://api.together.xyz/v1", true},
	{"nvidia", "NVIDIA NIM", "nvidia", "https://integrate.api.nvidia.com/v1", true},
	{"sambanova", "SambaNova", "sambanova", "https://api.sambanova.ai/v1", true},
	{"ollama", "Ollama (local)", "ollama", "http://127.0.0.1:11434/v1", false},
	{"custom", "Custom OpenAI-compatible", "", "", false},
}
