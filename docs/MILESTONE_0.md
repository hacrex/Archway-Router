# Milestone 0 — Gateway stabilization

Base: dfa23b357cfd686aef956263d278a36693bc6391. This first tranche preserves the Go module, CLI, config structure, existing public endpoints and dependencies.

## First tranche

- Baseline: existing all-package Go race suite on Linux (Go 1.24.13).
- Bound blocked response reads with optional response_idle_timeout_sec (default 120s); retain first-byte deadline and never splice streams after dispatch. Cancel rejected upstream responses before closing rather than waiting for error-body drain; cancel production retry backoff with the request context. Record broken reads against provider health (not client cancellation).
- Synchronize quota limit reads and budget cap snapshots, including the admin view; retain existing budget accounting semantics for compatibility.
- Re-read client key files and reject authentication on read/parse errors. Validate absolute provider URLs and refuse cross-origin upstream redirects (including redirect replay of POST bodies). Explicit loopback HTTP providers remain supported.
- Account for embeddings usage, cost, and bytes. Native Gemini now combines text parts and usage metadata, translates leading system instructions, skips incompatible requests before contacting the provider; native streaming, structured outputs, and tool calls are not implemented. Gemini-only unsupported requests still follow the existing all-targets-failed API path.
- Resolve token trim limits through aliases and preserve target metadata in auto combos.
- Regression tests cover stalled responses and error bodies, reload races, redirects, malformed keys and URLs, usage and adapter capabilities.

## Compatibility notes

The newly bounded idle wait affects intentionally idle streams; set response_idle_timeout_sec to a suitable positive duration for slow models. Cross-origin redirects, embedded credentials/query/fragment in provider base URLs, and malformed key files are intentionally refused. A configured provider is still trusted by this gateway; the redirect guard is not comprehensive SSRF or DNS rebinding protection. A localhost inference server can still proxy to cloud. These changes do NOT certify strict private execution.

## Second tranche — B03 strict budget ledger

- Implemented opt-in durable per-attempt reservations and pricing states, global/key/combo caps, restart recovery, conservative usage settlement and offline reconciliation. Existing configs default to legacy accounting. See [Strict budgeting](STRICT_BUDGET.md) for assumptions and operational limits.
- Added concurrency, retry, recovery, missing-usage, corruption, lock, and endpoint regression tests.

## Remaining Milestone 0 gates

- B01: extend baseline into explicit golden fixtures for every API, CLI and Docker invocation.
- B02: complete stream terminal-event validation and health semantics (first byte versus complete); explicit absolute request deadlines; additional fault and race tests.
- B03 follow-up: provider tariff/ceiling certification, journal retention/compaction, billing reconciliation automation and cross-platform runtime CI. Legacy JSONL accounting remains NOT a hard concurrent spending limit.
- B04: full native provider capability registry, complete Gemini streaming/multipart/tool behavior or explicit public API capability error, missing-usage confidence and cross-provider parity.
- B05: DNS/IP and egress policy (including DNS rebinding, proxies, private-mode runtime verification), key file multi-process writer hardening.
- B06: dependency license and provenance policies and SBOM generation/verification, release gates.
- Windows/macOS CI and existing release workflows must remain green. No desktop dependencies or GUI work in this tranche.
