# Archway parity roadmap

Archway matches the four reference routers on failure handling and is ahead on honest status, but it is behind on API surface, routing strategies and client setup. Work is ordered by what Hermes, free tiers and Claude Code need first.

References: Free Claude Code (FCC), OmniRoute, VansRouter and Manifest, compared from their READMEs on 2026-12-09.

Legend: [x] done, [ ] to do, [~] partly done.

## Phase 1: Claude Code and routing core

- [~] **Claude Code tier mapping.** Done: `aliases` in config.json (`"claude-opus-*": "smart"`, exact names win, then the longest pattern), and the Connect page now sets `ANTHROPIC_DEFAULT_OPUS_MODEL`, `..._SONNET_MODEL` and `..._HAIKU_MODEL`. Still to do: edit aliases in the UI. Reference: FCC.
- [ ] **Anthropic-style upstream adapter.** Forward `/v1/messages` natively to providers with an Anthropic endpoint (DeepSeek, custom), so tool calls and thinking blocks pass through without conversion. Needs the router to carry a request in either format. Reference: FCC, OmniRoute, VansRouter, Manifest.
- [x] **More routing strategies.** `round-robin`, `weighted` (per-target `weight`), `cost-optimized` (uses the pricing table, unpriced counts as free), `headroom` (uses provider rate-limit headers). `priority` is the same as fill-first. All selectable in the combo editor. Reference: OmniRoute lists 20, VansRouter 4.
- [~] **Auto combos.** Done: `auto` (most headroom first) and `auto/cheap` (cheapest first), built from every target in your combos. Still to do: `auto/fast` (needs latency tracking) and `auto/coding` (needs model knowledge). Reference: OmniRoute, Manifest.
- [x] **Tests.** Unit tests for each strategy, alias matching, auto combos and config validation. Still to do: an Anthropic passthrough test, once that adapter exists.

## Phase 2: More clients and operations

- [ ] **OpenAI Responses API.** `/v1/responses`, streaming and not, for Codex and newer OpenAI clients. Reference: FCC, OmniRoute, VansRouter.
- [ ] **Launchers.** `archway launch claude|codex|hermes|aider|opencode` starts the router if needed, sets the environment and runs the client. Reference: FCC.
- [x] **Doctor.** `archway doctor [-live]` checks config, secrets permissions, admin token, master key, data folder, port, providers, client keys and local servers, with a fix per problem. Tested.
- [~] **Budgets.** Done: global daily and monthly USD caps in config.json, requests refused with HTTP 402, spend shown on Overview. To do: caps per client key and per combo, switching to free targets instead of refusing, a warning at 80%, editing in the UI. Reference: Manifest.
- [x] **Local model discovery.** Providers page button and `archway doctor` detect Ollama, LM Studio and llama.cpp. Tested.
- [ ] **One-click client setup.** A Connect page action that writes the config for Claude Code, Codex, Hermes and Cline. Reference: FCC, VansRouter.
- [ ] **Free-tier tracker.** A page of each free provider's known daily limits, usage today and reset time. Reference: OmniRoute.

## Phase 3: Depth

- [ ] **Reasoning effort.** Per combo and per target (from client, off, low, medium, high). Reference: FCC.
- [ ] **Token trimming.** Optional, off by default, with a per-request bypass header. Reference: RTK and Headroom in FCC, OmniRoute, VansRouter.
- [ ] **Embeddings, images and audio passthrough.** Reference: OmniRoute.
- [ ] **Gemini generateContent API.** Reference: FCC.
- [ ] **Opt-in request body logs.** Off by default, with retention and redaction. Archway logs metadata only today, so this stays a deliberate switch. Reference: Manifest, VansRouter.
- [ ] **SQLite store.** Replaces the JSONL log. Needs a build on a machine with module access.
- [ ] **Preset growth.** More presets from the free-LLM list with their known limits.

## Install and distribution (added 2026-12-10)

Goal: install and run Archway like FCC does, on Windows, Linux and macOS, locally or in Docker.

- [x] **`archway setup`.** Creates the per-user config folder, a private env file with a fresh admin token and master key, and the data directory. Idempotent. Tested.
- [x] **Config lookup.** `-config`, then `ARCHWAY_CONFIG`, then `./config.json`, then the setup folder. `archway.env` next to the config is loaded and real environment variables win. Tested.
- [x] **`archway version`.** Version is stamped at release build time.
- [~] **`archway service install|uninstall|status`.** systemd user unit, launchd agent and Task Scheduler task. File generation and quoting are tested. Starting the service on each OS is not tested.
- [~] **Install scripts.** `scripts/install.sh` (tested, including checksum mismatch) and `scripts/install.ps1` (not run, no PowerShell here). Both verify SHA-256 and accept a local archive.
- [~] **Release pipeline.** `scripts/build-release.sh` builds six targets with checksums (tested). `.github/workflows/release.yml` publishes binaries and a multi-arch ghcr.io image on a version tag (not run).
- [x] **`archway update`.** Checksum-verified self-replace for tar.gz and zip, keeps `.old` on Windows. Tested against a local release server; not run against GitHub.
- [~] **`archway launch`.** Done and run end to end with a stand-in client: starts and stops the router, creates a key once, passes the exit code on. Claude Code and aider are fully configured; codex, hermes and opencode only get OpenAI variables. Not run against the real clients.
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
