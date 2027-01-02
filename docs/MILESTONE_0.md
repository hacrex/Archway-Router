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

## Third tranche — B04 provider capability engine

- Added model capability profiles, explicit known/unknown policy, pre-dispatch request feature filtering, authenticated client capability metadata, and enriched admin discovery across OpenAI-compatible, native Anthropic and native Gemini providers.
- Native Gemini plain-text generation and conservative usage handling improved. Unsupported translations now surface a capability error when no compatible target exists. See [Model capabilities](MODEL_CAPABILITIES.md).

## Fourth tranche — B05 and B06

- Opt-in local-only, cloud-only and hybrid provider policy, scoped client keys, DNS/IP-pinned HTTP transport, credential lifecycle hardening and privacy-sensitive metadata logging. See [Network policy](NETWORK_POLICY.md).
- Reviewed Go runtime/license inventory, SPDX per-platform binary SBOMs, archive verification, immutable workflow action refs, vulnerability gate and release/OCI provenance workflow. See [License and provenance](LICENSE_AND_PROVENANCE.md).

## Toolchain security remediation

- CI run 53185936556 failed on 30 reachable Go standard-library vulnerabilities. Upgrade build, CI and container compiler to Go 1.26.12 (security release 2026-12-08), retaining the Go 1.24 module language baseline. Official Linux toolchain checksum verified; all previously reviewed notice hashes and six target dependency graphs remain valid. The license gate now also enforces the reviewed compiler version.
- Hosted CI and vulnerability scan must pass before merging.

## Remaining Milestone 0 gates

- B01: extend baseline into explicit golden fixtures for every API, CLI and Docker invocation.
- B02: complete stream terminal-event validation and health semantics (first byte versus complete); explicit absolute request deadlines; additional fault and race tests.
- B03 follow-up: provider tariff/ceiling certification, journal retention/compaction, billing reconciliation automation and cross-platform runtime CI. Legacy JSONL accounting remains NOT a hard concurrent spending limit.
- B04 follow-up: live provider integration tests, automatic model capability verification, exact input/modality token accounting and full native Gemini streaming/multimodal/tool parity. Core registry and explicit unsupported-capability path are implemented.
- B05 follow-up: actual offline runtime validation, OS/firewall isolation, OS keychain, broader secret detection and audit tamper protection. Core provider transport and multi-process key writer protections are implemented.
- B06 follow-up: hosted vulnerability and cross-platform CI results, Docker image SBOM/attestation validation and supported Go toolchain review. Core dependency/license/SBOM/release gate implemented.
- Windows/macOS CI and existing release workflows must remain green. No desktop dependencies or GUI work in this tranche.

## Final stabilization — initial B02 follow-up

- An optional `request_timeout_sec` bounds total upstream dispatch, retries and response reads; zero (default) preserves existing durations. A deadline before dispatch returns HTTP 504; a deadline after response headers interrupts the original response, never retries or splices. It does not bound upload time, downstream client writes or arbitrary external work.
- Strict-budget completion now recognizes the correct upstream protocol's terminal event and final usage shape (chat, Responses, native Anthropic). Provider error, failed/incomplete Responses events and wrong-protocol terminal events prevent settlement. The observer does not rewrite existing streams.
- Remaining: full SSE framing validation, converter truncation behavior, stream health semantics, golden API/CLI/Docker fixtures and live-runtime verification.

## M0 gateway exit criteria — final B01/B02 follow-up

- One shared bounded SSE decoder handles fragmented, multiline, LF/CRLF/CR frames and ignores comments. Only blank-line-dispatched events count. Missing/invalid/oversized terminal events or payload errors retain strict budget reservations. A legitimate Responses `response.incomplete` is a protocol end, but not a successful billing settlement.
- Translated Anthropic streams emit a generic error, not synthetic successful completion, on incomplete or malformed upstream SSE. Native chat, Responses and Anthropic streams preserve wire bytes; incomplete streams are recorded with `stream_outcome` and do not count as provider successes. Converting streams and native passthrough never retry after dispatch.
- Circuit health and last-good routing for API streams are finalized at completion, not first byte; transport failures are counted once and cancellation/abandoned reads remain neutral. The selected protocol is bound to the response, even across config reloads.
- Offline golden smoke tests exercise the compiled CLI (`version`, `check`, `keys create/list/revoke`, `ping`, `stats`, `serve`), authenticated health/model/capability/chat/Responses/embeddings/Messages/count-tokens and admin routes, byte-exact passthrough, and local-only denial. CI runs this on Linux, Windows and macOS and in the built Docker image (Linux host network, no publication).
- An opt-in live runtime smoke supports already-running Ollama, LM Studio or llama.cpp at numeric loopback. It does not install runtimes, download models or send cloud requests.

### Acceptance commands

```sh
go vet ./...
go test -race -count=1 ./...
go build -buildvcs=false -o archway-smoke ./cmd/archway
python3 scripts/smoke-gateway.py --binary ./archway-smoke
python3 scripts/release-evidence.py lint
sh scripts/build-release.sh dev
# On Docker-capable Linux, no push:
docker build --tag archway-ci-smoke .
python3 scripts/smoke-gateway.py --docker-image archway-ci-smoke
# Optional: start and load a model in the local runtime first:
python3 scripts/smoke-gateway.py --binary ./archway-smoke --runtime-base http://127.0.0.1:11434/v1 --runtime-model YOUR_INSTALLED_MODEL
```

### Explicit release and later milestone dependencies

M0 is the gateway foundation, not certification of every provider or operating system. Real provider billing reconciliation/tariff certification, production journal retention, real model weights/runtime installation and offline/firewall isolation, OS keychain migration, full Gemini modality/tool/streaming support, and live provider/launcher integration remain separate follow-ups. Container publishing, OCI attestations, OS package signing and actual release artifact distribution require a separately approved release. Golden tests cover gateway routes and core CLI; system service installation and third-party client launchers retain existing unit tests, not live OS service certification. Do not claim the optional live-runtime or hosted Docker smoke passed until actually executed.
