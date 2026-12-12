# Agent 2: OpenAI Responses API (P0-2)

## Mission
Implement `POST /v1/responses` (streaming and non-streaming) for Codex and newer OpenAI clients.

## Scope
- `internal/api/api.go` — add `POST /v1/responses` handler
- `internal/adapter/adapter.go` — OpenAI adapter posts to `/v1/responses` instead of `/v1/chat/completions` when route is Responses
- `internal/router/router.go` — `Resolve` may need a Responses-aware target (same combos, different upstream path)

## Acceptance criteria
- `POST /v1/responses` (streaming and non-streaming) returns OpenAI-style Responses API shape
- Works through fallback/combos like chat/completions
- `go test -race ./...` passes

## Files to create/modify
- `internal/api/api.go` (modify)
- `internal/adapter/adapter.go` (modify)
- `internal/router/router.go` (modify)
- `internal/api/api_test.go` (extend)
