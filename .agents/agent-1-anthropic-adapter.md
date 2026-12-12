# Agent 1: Anthropic Upstream Adapter (P0-1)

## Mission
Forward `/v1/messages` natively to providers that have an Anthropic endpoint (DeepSeek, custom) so tool calls and thinking blocks pass through without OpenAI conversion. Router must carry a request in either format.

## Scope
- `internal/anthropic/` — add request-kind discriminator (OpenAI vs Anthropic)
- `internal/adapter/adapter.go` — `Adapter` interface gains `DoAnthropic` or a `Kind` field on `Request`; add `Anthropic` adapter implementation that posts to `/v1/messages`
- `internal/router/router.go` — `Provider` gets a `type` field (`openai` | `anthropic`); `Dispatch` chooses adapter by provider type
- `internal/config/config.go` — `Provider.Type` accepts `anthropic`
- `internal/api/messages.go` — when target provider is Anthropic-type, forward the raw Anthropic body instead of translating

## Acceptance criteria
- A provider with `type: anthropic` and an Anthropic base URL receives `/v1/messages` requests unchanged (tools, thinking blocks pass through)
- OpenAI-format clients still work on OpenAI-type providers
- Unit test: fake Anthropic provider receives raw Anthropic-format body
- `go test -race ./...` passes

## Files to create/modify
- `internal/adapter/adapter.go` (modify)
- `internal/config/config.go` (modify)
- `internal/router/router.go` (modify)
- `internal/api/messages.go` (modify)
- `internal/anthropic/anthropic_test.go` (extend or new test)

## From awesome-free-llm-apis (provider candidates for Anthropic type)
- Z AI (Zhipu AI) — baseUrl: https://open.bigmodel.cn/api/paas/v4, models: GLM-4.7-Flash, GLM-4.5-Flash, GLM-4.6V-Flash
