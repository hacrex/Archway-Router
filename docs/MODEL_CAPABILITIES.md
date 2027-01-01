# Model discovery and capability-aware routing (Milestone 0 / B04)

Archway keeps the existing Go gateway and OpenAI-compatible API. Capabilities
are evaluated before any provider request or strict-budget reservation. Three
states are used: supported, unsupported, unknown. Adapter (gateway protocol),
operator-declared model support, and upstream advertised metadata are separate.
Discovery never grants authority, changes pricing, or automatically edits
routing configuration.

## Model configuration

Example only; confirm capabilities and limits for the actual model/server.
Merge these fields into your existing config rather than replacing it.

```json
{
  "require_known_capabilities": false,
  "model_capabilities": {
    "ollama/example-model": {
      "features": {
        "chat": "supported",
        "streaming": "supported",
        "tools": "unknown",
        "structured_output": "unknown",
        "vision": "unsupported",
        "embeddings": "unsupported"
      },
      "context_window": 8192,
      "max_input_tokens": 8192,
      "max_output_tokens": 2048
    }
  }
}
```

A provider can be labeled with `"execution": "local"`, `"cloud"` or
`"unknown"`. Missing labels are unknown. The separate loopback endpoint flag
is an address classification, not a verified privacy boundary (a loopback
server can proxy). Managed UI providers continue to work with unknown
classification. Provider labels are not a local-only execution policy.

Supported feature names: chat, messages (native Anthropic), responses,
embeddings, streaming, tools, structured_output, vision, audio, reasoning.
Explicit unsupported always skips the target; unknown is permissive by default
for backward compatibility. With `require_known_capabilities: true`, unknown
requested features are skipped as well. This is based on operator assertions,
not a capability certification. An adapter limitation cannot be overridden by
model configuration. Feature recognition covers common OpenAI and Anthropic
request shapes but not all provider-specific extensions or every combination.

Metadata limits are different from strict-budget billing ceilings. Requested
explicit output tokens are checked against configured max output and context
window. Input and context limits are descriptive; exact input/output aggregate
context enforcement requires a model tokenizer and modality accounting and is
not implemented. The existing optional estimated message trimming is unchanged.

## APIs

- `GET /v1/models`: unchanged existing OpenAI-compatible model list.
- `GET /v1/archway/capabilities?model=hermes`: requires an ordinary client API
  key authorized for the requested model, combo or alias. Returns configured
  per-target adapter/model/effective support and token limit information without
  provider URLs, credentials or a network call. Provides upstream protocol
  features, rather than a promise every feature works on every public endpoint.
  Target order is configuration order, not necessarily dynamic routing order.
- `GET /admin/api/models?provider=ollama`: requires admin credentials; returns
  the existing string `models` list plus a detailed `catalog` array. It calls
  the configured provider's model endpoint using its provider credential.
  Advertised models are not necessarily loaded, healthy, or allowed by client
  keys. Upstream limits/methods are informational and not automatically used
  for admission or strict budget. Listings are bounded (15 seconds, 8 MiB per
  page, 32 pages for native paginated APIs, at most 3000 returned model IDs).
- `GET /admin/api/discover`: existing loopback scan of default local runtimes
  (Ollama, LM Studio, llama.cpp). No redirects or proxy; numeric loopback
  addresses only, bounded response size and timeout. It does not download or
  start models or expand the scan to the LAN.

Native listing uses the provider's own documented route:
- OpenAI-compatible: GET /models relative to configured API root.
- Anthropic: GET /v1/models, cursor pagination.
- Gemini: GET /v1beta/models, page-token pagination.

Native roots remain the same as existing inference config (without /v1 or
/v1beta for native adapters). Official Gemini host uses the API-key header;
custom Gemini-compatible endpoints retain legacy bearer authentication.
Discovery refuses redirects. It does not enforce comprehensive network egress
policy, which remains a later milestone.

When all targets are rejected by capability checks, the OpenAI-shaped API
returns HTTP 400 with code `unsupported_capability` (Anthropic API returns its
native error shape). If some compatible targets are unavailable, normal
upstream-unavailable/budget errors apply. The router does not change
provider health, consume provider quota, or reserve costs for targets skipped
on capability grounds. Existing routing/fallback strategies remain in place.

## Native Gemini scope

Supports non-streaming plain text chat, leading system instructions, multiple
text parts, temperature, top-p, stop sequences and explicit output limit.
Maps stop, length and content-filter finish reasons, omits thought-text parts
and leaves incomplete usage unreported (strict budget retains the reservation).
Keeps cache metadata for conservative accounting. Streaming, native Gemini
tools, multimodal content, embeddings, and structured output are not translated;
they are explicitly rejected or routed to a compatible alternative. Other
provider-specific parameters and response formats need dedicated adapters.

References for implementation contracts:
- https://ai.google.dev/api/models
- https://ai.google.dev/api/generate-content
- https://platform.claude.com/docs/en/api/models/list

## Verification limitations

Provider integrations are regression-tested with deterministic mock HTTP
servers, not live paid API credentials. No model weights are downloaded and
no inference runtime is started. Full capability discovery/verification,
tokenizer-based input limits, local runtime lifecycle/install and native
Gemini streaming/tool/vision parity remain future work.
