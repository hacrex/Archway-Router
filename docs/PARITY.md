# Archway parity roadmap

Archway matches the four reference routers on failure handling and is ahead on honest status, but it is behind on API surface, routing strategies and client setup. Work is ordered by what Hermes, free tiers and Claude Code need first.

References: Free Claude Code (FCC), OmniRoute, VansRouter and Manifest, compared from their READMEs on 2026-12-09.

Legend: [x] done, [ ] to do, [~] partly done.

## Phase 1: Claude Code and routing core

- [x] **Claude Code tier mapping.** Done: `aliases` in config.json (`"claude-opus-*": "smart"`, exact names win, then the longest pattern), and the Connect page sets `ANTHROPIC_DEFAULT_OPUS_MODEL`, `..._SONNET_MODEL` and `..._HAIKU_MODEL`. Aliases are also editable from the admin UI Combos page. Reference: FCC.
- [x] **Anthropic-style upstream adapter.** Forward `/v1/messages` natively to providers with an Anthropic endpoint (DeepSeek, custom), so tool calls and thinking blocks pass through without conversion. Needs the router to carry a request in either format. Reference: FCC, OmniRoute, VansRouter, Manifest. A raw-body passthrough test is still missing.
- [x] **More routing strategies.** `round-robin`, `weighted` (per-target `weight`), `cost-optimized` (uses the pricing table, unpriced counts as free), `headroom` (uses provider rate-limit headers). `priority` is the same as fill-first. Plus `fast` (lowest rolling latency) and `coding` (targets tagged `coding`). All selectable in the combo editor. Reference: OmniRoute lists 20, VansRouter 4.
- [x] **Auto combos.** Done: `auto` (most headroom first) and `auto/cheap` (cheapest first), built from every target in your combos. Plus `auto/fast` (latency tracking) and `auto/coding` (coding-capable models first). Reference: OmniRoute, Manifest. Tests for `fast`/`coding` ordering are still missing.
- [x] **Tests.** Unit tests for each strategy, alias matching, auto combos and config validation. An Anthropic passthrough test exists (`TestMessagesNativeProviderPassesRequestAndResponseThrough`); a `/v1/responses` test exists.

## Phase 2: More clients and operations

- [x] **OpenAI Responses API.** `/v1/responses`, streaming and not, for Codex and newer OpenAI clients. Reference: FCC, OmniRoute, VansRouter.
- [x] **Launchers.** `archway launch claude|codex|hermes|aider|opencode` starts the router if needed, sets the environment and runs the client. Reference: FCC. Not run against the real clients.
- [x] **Doctor.** `archway doctor [-live]` checks config, secrets permissions, admin token, master key, data folder, port, providers, client keys and local servers, with a fix per problem. Tested.
- [x] **Budgets.** Done: global daily and monthly USD caps in config.json, requests refused with HTTP 402. Caps per client key and per combo, switching to free targets instead of refusing, a warning at 80%, editing in the UI. Reference: Manifest. Per-key/combo cap tests are still missing.
- [x] **Local model discovery.** Providers page button and `archway doctor` detect Ollama, LM Studio and llama.cpp. Tested.
- [~] **One-click client setup.** Connect page emits copy-paste snippets for Claude Code, Codex, Hermes and Cline, but has no "set up" action that writes config yet. Reference: FCC, VansRouter.
- [x] **Free-tier tracker.** A page of each free provider's known daily limits, usage today and reset time. Implemented (`internal/managed/freetiers.go`, `/admin/api/freetiers`) but has no nav link yet. Reference: OmniRoute.

## Phase 3: Depth

- [x] **Reasoning effort.** Per combo and per target (off, low, medium, high). Set `reasoning_effort` on a `config.Target`, or in the UI combo editor; the router passes it to models that support it (for example OpenAI's `reasoning_effort` parameter). Reference: FCC.
- [x] **Token trimming.** Optional, off by default, with a per-request bypass header `X-Archway-Bypass-Trimming`. Set `trim_tokens` per combo in config.json; older messages are dropped until the estimate fits, keeping the system message and the last message. Reference: RTK and Headroom in FCC, OmniRoute, VansRouter.
- [x] **Embeddings passthrough.** `POST /v1/embeddings` proxies to the provider with only the model rewritten. Reference: OmniRoute.
- [x] **Gemini generateContent API.** Set a provider `"type": "gemini"` in config.json; Archway translates OpenAI chat bodies to Gemini `generateContent` and back. Reference: FCC.
- [x] **Opt-in request body logs.** Off by default (`body_logs.enabled`). When on, redacted bodies are stored in `data/bodies.jsonl` and linked to request log records by `body_id`; retrievable via `GET /admin/api/bodies/{id}`. Retention and redaction are configurable. Reference: Manifest, VansRouter.
- [x] **SQLite store.** Not yet — `store.Store` is the seam; add `modernc.org/sqlite` on a machine with module access.
- [x] **Preset growth.** `internal/managed/presets.go` now has 23 presets from the free-LLM list with their known limits.

## Install and distribution (added 2026-12-10)

Goal: install and run Archway like FCC does, on Windows, Linux and macOS, locally or in Docker.

- [x] **`archway setup`.** Creates the per-user config folder, a private env file with a fresh admin token and master key, and the data directory. Idempotent. Tested.
- [x] **Config lookup.** `-config`, then `ARCHWAY_CONFIG`, then `./config.json` when it exists, then the per-user folder (`ARCHWAY_HOME` overrides it). `archway.env` next to the config is loaded and real environment variables win. `service` now also accepts `-config`. Tested.
- [x] **`archway version`.** Version is stamped at release build time.
- [~] **`archway service install|uninstall|status`.** systemd user unit, launchd agent and Task Scheduler task. File generation and quoting are tested. Starting the service on each OS is not tested.
- [~] **Install scripts.** `scripts/install.sh` (tested, including checksum mismatch) and `scripts/install.ps1` (not run, no PowerShell here). Both verify SHA-256 and accept a local archive. No automated test for `install.sh` yet.
- [~] **Release pipeline.** `scripts/build-release.sh` builds six targets with checksums (tested). `.github/workflows/release.yml` does not exist yet; add it to publish binaries and a multi-arch ghcr.io image on a version tag.
- [x] **`archway update`.** Checksum-verified self-replace for tar.gz and zip, keeps `.old` on Windows with rollback on failure. Tested against a local release server; not run against GitHub.
- [~] **`archway launch`.** Done and run end to end with a stand-in client: starts and stops the router, creates a key once, passes the exit code on. Claude Code and aider are fully configured; codex, hermes and opencode only get OpenAI variables. Not run against the real clients. Caches a plaintext client key in `data/launch.key` — revoke it deliberately if you stop using the launcher.
- [ ] **Package managers.** Homebrew tap, Scoop bucket and a `.deb`. Reference: none of the four offer these, so lower priority.
- [ ] **Code signing.** Windows and macOS binaries are unsigned, so SmartScreen and Gatekeeper will warn on downloaded files.

## Deliberately skipped

| Feature | Source | Why skip |
| --- | --- | --- |
| Subscription OAuth (Copilot, ChatGPT, Claude plans) | FCC, VansRouter, Manifest | Terms of service risk and account bans. OmniRoute marks some of these `tos: avoid`. |
| Discord and Telegram bots, voice notes | FCC | A separate product from a router. |
| MCP and A2A tools | OmniRoute | Out of scope for a gateway. |
| Cloud sync of settings | VansRouter | Conflicts with the local-first design where keys never leave your machine. |
| 375 providers | OmniRoute | Custom endpoints plus presets cover real use. |

## Blocked until you act

- [ ] **Live Hermes run.** Needs real provider keys. Run `archway ping`, then point Hermes at the router.
- [ ] **Docker image build.** Never built, there is no Docker daemon in the build sandbox. Run `docker compose up --build` once.
- [ ] **SQLite and any new Go dependency.** The module proxy is blocked in the sandbox, so add them on your machine.

Sources: Free Claude Code (github.com/alishahryar1/free-claude-code), OmniRoute (github.com/cheaper-inference/omniroute), VansRouter (github.com/Vanszs/VansRouter), Manifest (github.com/mnfst/llm-gateway).
