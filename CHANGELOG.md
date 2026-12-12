# Changelog

## Unreleased (this session)

### Fixed
- Admin UI: the Aliases card rendered blank rows and the remove button never appeared; aliases cannot be removed from the UI. Fixed by passing data objects to `table()` instead of pre-built `<tr>` nodes.
- Admin UI: the Free tiers page had the same blank-table defect and was not linked from the nav. Fixed and linked.
- Admin UI: editing or duplicating a combo silently dropped each target's `tags`, disabling the `coding` strategy on that combo. `tags` now round-trips through the editor.
- Admin UI: `warning_pct` never round-tripped; any budget save reset it to 80. The overview now returns `warning_pct` and the editor respects a configured value.
- Admin UI: sign-out left previous session data in the DOM; in-flight renders could commit after logout. `showLogin` now bumps `routeGen` and clears `#main`.
- Admin UI: overlapping 5-second auto-refreshes could overwrite newer data; no in-flight guard yet (refresh is still coarse-grained).
- Admin UI: login screen had no fallback when JavaScript fails; added a `<noscript>` note pointing at the CLI.
- `archway service` ignored `-config`/`ARCHWAY_CONFIG` and always installed the default per-user config path. It now accepts `-config`.
- `router.SetAdapter` raced with in-flight dispatch; it now takes the router write lock and dispatch reads through `adapterOf`.
- Windows self-update could leave no `archway.exe` if the final rename failed; it now restores the previous binary from `.old`.
- `internal/admin/admin.go` scanned the request log twice per Overview request and kept a dead no-op loop in the keys handler; it now summarizes once and aggregates once.
- `internal/api/count_tokens` now validates the Anthropic body and the model before answering.
- `internal/api/usage.go` only kept the last usage chunk seen, losing Anthropic `input_tokens` (message_start) when `output_tokens` arrived later (message_delta); it now keeps the maximum of each.
- Native Anthropic responses were re-converted as OpenAI, dropping thinking blocks and tool usage; they now pass through untouched.
- Test: `internal/managed/managed_test.go` asserted file mode 0600, which Windows cannot represent; it now skips that assertion on Windows.

### Added
- Phase C depth items:
  - C1 Reasoning effort per combo/target (`reasoning_effort` on `config.Target`, UI
    dropdown in the combo editor; passed to models that support it).
  - C2 Optional token trimming per combo (`trim_tokens`, bypass header
    `X-Archway-Bypass-Trimming`).
  - C3 Embeddings passthrough (`POST /v1/embeddings`).
  - C4 Gemini `generateContent` API (`"type": "gemini"` providers).
  - C5 Opt-in request body logs (`body_logs.enabled`, `GET /admin/api/bodies/{id}`,
    redaction and retention).
- Tests: `/v1/responses` proxying, streaming usage, bad requests (`internal/api/responses_test.go`).
- Tests: native Anthropic upstream passthrough (request, response, stream, fallback from OpenAI target) (`internal/api/native_test.go`).
- Tests: token trimming (`internal/api/trim_test.go`), Gemini adapter (`internal/adapter/gemini_test.go`), body log (`internal/store/bodies_test.go`), embeddings proxy (`internal/api/responses_test.go`).
- `internal/store/bodies.go` — opt-in body log linked to request records by `body_id`.
- `GET /admin/api/bodies/{id}` admin endpoint to retrieve a stored body.
- `LICENSE` (MIT), `.gitignore`, `.gitattributes` (LF normalisation).
- Free-tier tracker page backend (`internal/managed/freetiers.go`) and `/admin/api/freetiers`.

### Docs
- README, TODO.md, docs/PARITY.md, COMPACTION.md synced to the code: P0-1 through P0-5 are marked done, install scripts/doc paths corrected, `.github/workflows/release.yml` no longer claimed to exist.
- New `CHANGELOG.md`.

## v0.10 (checkpoint, one commit)

- Proxy core: chat completions with SSE streaming, /v1/models, OpenAI-compatible adapters, client keys (SHA-256, lr- prefix, per-key allow-list), metadata-only request log.
- Resilience: combos with eight strategies, numbered provider keys with cooldown, retries with backoff, per-provider RPM/concurrency limits, circuit breaker with half-open probe, 5-minute model lockout on 404, ad hoc provider/model combos, auto/auto/cheap, rate-limit header parsing and key cooldown, daily per-provider quota, budgets (global daily/monthly USD caps, HTTP 402), Anthropic Messages translation + count_tokens, admin UI (Overview, Providers, Combos, Client keys, Requests, Playground, Connect), encrypted provider-key vault, hot config reload, CLI (setup, serve, service, doctor, update, launch, check, keygen, ping, stats, keys, version), install scripts, Docker, release script.
- Not in v0.10: native Anthropic upstream, /v1/responses, UI aliases, per-key/combo budgets, auto/fast, auto/coding, free-tier tracker (added in this session instead).

Earlier versions (v0.1–v0.9): not recorded in this repo; features accumulated per the phase tables in TODO.md and docs/PARITY.md.
