# Archway

A small OpenAI-compatible LLM gateway written in Go. This scaffold covers roadmap
phases 1 and 2 (proxy core and resilience layer), with parts of phase 3 shipped:
usage/cost logging, budgets, and the admin UI. It is built for Hermes and other
agents that live on free-tier providers.

## What works

Phase 1, proxy core
- `POST /v1/chat/completions` with SSE streaming passthrough, flushed per read
- `GET /v1/models` listing your combos
- OpenAI-compatible adapter (Groq, OpenRouter, Ollama, Together, Cerebras, ...)
- Client keys, auth always on, SHA-256 hashes only on disk, per-key combo allow-list
- Request log (metadata only: no headers, keys or message content)

Phase 2, resilience
- Combos: ordered target lists, addressed by the `model` field
- Strategies: `priority`, `last-good`, `round-robin`, `weighted`, `cost-optimized`, `headroom`, `fast` (lowest rolling latency) and `coding` (prefers targets tagged `coding`)
- Numbered provider keys (`key_envs`), key 1 first, next key when one cools down
- Retries with backoff, per-provider RPM and concurrency limits (non-blocking: a full provider is skipped, not queued)
- Circuit breaker per provider, with half-open probe
- Model lockout for 5 minutes on upstream 404
- `provider/model` works as an ad hoc one-target combo
- Built-in auto combos: `auto` (most headroom first), `auto/cheap` (cheapest first), `auto/fast` (lowest latency) and `auto/coding` (coding models first)
- Rate-limit header parsing (`x-ratelimit-*`), key cooldown until reset (documented below)
- Daily quota per provider (requests + tokens, UTC reset)

## Usage, cost and quotas (phase 3, partial)

- Every request logs `tokens_in`, `tokens_out` and `cost_usd`. Tokens come from the
  provider's `usage` object. For streams the router adds
  `stream_options.include_usage` to the request (unless the client set it), so
  clients get one extra final chunk with empty `choices`. If a provider rejects
  that option, set `"disable_stream_usage": true`.
- `pricing` is keyed `provider/model`, USD per million tokens. Unlisted models cost 0.
  The numbers in `config.example.json` (prices and daily limits) are placeholders:
  copy real values from each provider's pricing and rate-limit pages.
- `daily_requests` and `daily_tokens` per provider reset at 00:00 UTC. A target whose
  provider is over budget is skipped, and the next target is used. Counts are rebuilt
  from the request log on startup.
- `archway stats [-since 24h]` prints requests, errors, tokens, cost and latency per
  target, plus today's quota use.
- Not done: SQLite (the module proxy is blocked in this sandbox, so the log is still
  JSON lines behind the `Store` interface).

## Provider rate-limit headers

On every upstream response the router reads the provider's own `x-ratelimit-*` headers
(remaining requests and tokens, reset time; durations like `2m59.56s`, plain seconds, and
epoch timestamps are understood). This makes free-tier handling proactive:

- A key that reports **zero remaining** is cooled until its reset time, so the router does
  not burn a request on a certain 429. With several keys it moves to the next key. With one
  key it skips to the next target without calling the provider at all.
- A 429 with no `Retry-After` cools the key for the provider's reset time instead of a fixed 30s.
- The Overview and Providers pages show a **Headroom** column: what the provider says is
  left and when it resets. It disappears after the reset time rather than showing stale data.

Providers that send no such headers behave exactly as before (daily limits you configure
and 429 handling still apply). Header names vary between providers, so check Headroom
after your first request to each one.

## Reasoning effort

Each target can carry a `reasoning_effort` (off, low, medium, high). The router passes it
to models that support it (for example OpenAI's `reasoning_effort` parameter). Empty means
the provider default applies. Set it per target in config.json or in the UI combo editor.

## Token trimming

Set `trim_tokens` per combo to cap estimated input tokens. When a request exceeds it and
the client does not send `X-Archway-Bypass-Trimming: 1`, older messages are dropped until
it fits, keeping the system message and the last message. Off by default (0).

## Embeddings

`POST /v1/embeddings` proxies to the provider with only the model rewritten, so embedding
models work through the same combos, strategies and fallbacks as chat completions.

## Gemini

Set a provider `"type": "gemini"` in config.json. Archway translates OpenAI chat bodies to
Gemini's `generateContent` endpoint and converts answers back to the OpenAI chat shape, so
Gemini models can sit in any combo alongside OpenAI-compatible providers.

## Opt-in request body logs

Off by default. Set `"body_logs": {"enabled": true}` to store redacted request bodies in
`data/bodies.jsonl`, linked to request log records by `body_id`. Bodies whose keys look
like secrets are redacted when `redact_keys` is on. Retrieve a stored body with
`GET /admin/api/bodies/{id}`. Retention (`max_days`) and size (`max_bytes`) are configurable.

## Anthropic API (Claude Code and friends)

`POST /v1/messages` and `/v1/messages/count_tokens` accept the Anthropic format and
are translated to the OpenAI adapters, including system prompts, images, tools,
tool results and streaming. Use a combo name as the model. For Claude Code:

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export ANTHROPIC_AUTH_TOKEN=lr-...        # your client key
export ANTHROPIC_MODEL=deepseek           # a combo name
export ANTHROPIC_SMALL_FAST_MODEL=deepseek
claude
```

Check the Claude Code docs for the current model variable names, they have changed
between releases. Limits: thinking blocks and Anthropic-only server tools (web search)
are dropped, `count_tokens` is an estimate, and the provider must support tool calling
for agent work. Unlike a direct connection to DeepSeek's `/anthropic` endpoint, this
path gives you fallback, quotas and logging.

## Admin UI

Set `ARCHWAY_ADMIN_TOKEN` (16+ characters) and open `http://127.0.0.1:8787/admin/`.
Without the token the UI is not served at all. Pages: Overview (with a setup checklist),
Providers, Combos, Client keys (create and revoke), Requests, Playground, Connect
(copy-paste snippets for Hermes and Claude Code), and Free tiers (documented free-tier
limits next to your usage). It is a plain embedded page with no external assets, a strict
Content-Security-Policy, and every call needs the token.

### What the UI shows you (v0.6)

- **Attempt trail.** On the Requests page, Details shows every target tried for a request and why it moved on (for example `flaky/m: key 1 rate limited (429)` then `solid/m: ok`).
- **Honest provider status.** untested, healthy, degraded, rate limited, circuit open or probing, with the last error and last success. A provider nobody has called is "untested", not "healthy".
- **Client errors are separate.** A wrong model name or a bad request is counted as a client error and is left out of the success rate.
- **Privacy controls.** Opt-in protected local-only, cloud-only and hybrid routing, scoped client keys and bounded provider transport. See [network policy](docs/NETWORK_POLICY.md).
- **Model discovery.** The combo editor lists advertised models from OpenAI-compatible, native Anthropic and native Gemini endpoints, warns when a name is not in the list, and has a Test button per target (disabled in strict budget mode). See [model capabilities](docs/MODEL_CAPABILITIES.md) for optional capability-aware routing and the authenticated catalog APIs.
- **Duplicate.** config.json providers and combos can be copied into the UI as `<name>-copy` and edited there. Keys are never copied.
- **Trends and filters.** 24 hour request chart, traffic per client key, last used per key, and Requests filters by result, client key and model.
- **Phones and accessibility.** Tables turn into cards on narrow screens, skip link, current page marked, focus moves to the content on navigation. Auto refresh does not redraw unchanged content and pauses while you type.

### Editing providers and combos from the UI

Run `archway keygen`, set the output as `ARCHWAY_MASTER_KEY`, and restart. Then the
Providers and Combos pages can add, edit and delete entries, with presets for common
OpenAI-compatible providers (Groq, OpenRouter, DeepSeek, Gemini, Cerebras, Mistral,
Together, NVIDIA NIM, SambaNova, Ollama). Changes are validated, saved, and applied to the
running router at once, with no restart. Breaker state, key cooldowns, daily quota counts
and last-good choices carry over.

- Provider keys are encrypted with AES-256-GCM under the master key, which exists only in
  the environment. Each key is bound to its provider name, so blobs cannot be swapped.
  `data/managed.json` (mode 0600) never contains a plaintext key, and the UI only ever
  shows the last four characters.
- Lose the master key and the stored keys are unreadable. The server refuses to start with
  a wrong or missing key instead of silently dropping them. Back it up.
- Without a master key the UI still manages combos and keyless providers like Ollama.
- Entries from `config.json` show as read-only in the UI. Edit the file for those.
  UI entries and file entries cannot share a name.
- Pricing, retries and breaker settings stay in `config.json` for now.

## Strategies, auto combos and aliases (v0.8)

Each combo has a strategy:

| Strategy | Behaviour |
| --- | --- |
| `priority` | Always start at the top (the same as fill-first). |
| `last-good` | Start with the target that worked last. |
| `round-robin` | Take turns, starting one after the last target that served. |
| `weighted` | Share traffic by each target's `weight` (default 1). |
| `cost-optimized` | Cheapest first, from the `pricing` table. A target with no price counts as free. |
| `headroom` | Most requests left first, from the provider's rate-limit headers. |
| `fast` | Lowest rolling request latency first; unmeasured targets keep their order. |
| `coding` | Targets tagged `coding` (or with `code` in the model name) first. |

Fallback always applies: a target that is locked out, over quota, circuit-open or failing is skipped whatever the strategy.

Two built-in models need no setup: `auto` (headroom order) and `auto/cheap` (cheapest first).
Two more: `auto/fast` (lowest rolling latency) and `auto/coding` (coding models first).
All four use every target that appears in your combos.

`aliases` in config.json map a name a client insists on to a combo. `*` matches any run of characters, exact names win, then the longest pattern:

```json
"aliases": { "claude-opus-*": "smart", "claude-*haiku*": "fast" }
```

Aliases can also be created, edited and removed on the Combos page of the admin UI; they are saved to `data/managed.json` and aliases defined in config.json stay read-only.

A client key restricted to certain combos is checked against the name the client sent, so list the alias name too.

The full feature plan against Free Claude Code, OmniRoute, VansRouter and Manifest is in `docs/PARITY.md`.

## Everyday commands (v0.10)

| Command | What it does |
| --- | --- |
| `archway doctor [-live]` | Checks config, secrets file permissions, admin token, master key, data folder, port, providers, client keys and local servers. Every problem comes with a fix. `-live` also sends one tiny request to each target. |
| `archway launch claude` | Starts the router if it is not running, points the client at it with a key of its own, runs it, and stops the router it started when the client exits. Also `aider`, `codex`, `hermes`, `opencode`. Pick the model with `-model NAME`; the default is your first combo. Claude Code and aider are set up fully. For the others only the standard OpenAI variables are set, so choose the model inside the client. |
| `archway update` | Replaces this binary with the latest release after checking its SHA-256. Needs `ARCHWAY_REPO=owner/repo` unless the build already knows it. |

**Budgets.** Set a cap in `config.json` and restart:

```json
"budget": { "daily_usd": 5, "monthly_usd": 50 }
```

By default (legacy budget mode), spend comes from the request log and your `pricing` table, so only priced targets count and free tiers cost nothing. Once a cap is reached, paid targets are skipped and a free (unpriced) target serves if one exists; otherwise requests get HTTP 402 `budget_exceeded` until 00:00 UTC (daily) or the 1st (monthly). The Overview page shows spend against each cap.

For opt-in durable per-attempt reservations, explicit free/paid/unknown pricing, and crash recovery, see [Strict budgeting](docs/STRICT_BUDGET.md). Legacy budgets are not hard concurrent spending limits.

You can also set caps per client key and per combo (`budget.keys` and `budget.combos` in config.json, or on the admin UI), each with its own daily and monthly limit. `warning_pct` (default 80) shows a warning banner on the Overview once a cap is that far spent.

**Local servers.** The Providers page has a Detect local servers button. It looks for Ollama (11434), LM Studio (1234) and llama.cpp (8080) on this computer and offers to add them. `archway doctor` lists them too.

## Check your setup

```bash
archway check             # config is valid, how many keys each provider has
archway ping              # one tiny real request to every target, reports what works
archway ping -combo hermes
```

`ping` uses your real keys and a little quota. Run it before pointing Hermes at the router.

## DeepSeek

DeepSeek speaks the OpenAI chat format, so it is just another provider
(`base_url` is `https://api.deepseek.com`, key in `DEEPSEEK_API_KEY`). The example
config has a `deepseek` combo (pro, then flash) and uses flash as a paid-but-cheap
step in the `hermes` chain. Check model names against the DeepSeek docs, since
they change. Response bodies pass through untouched, so fields like
`reasoning_content` reach the client as sent.

Not yet supported: DeepSeek's Anthropic-compatible endpoint (`/anthropic`) called
directly by the client. Instead, point the client at Archway and give DeepSeek
`"type": "anthropic"` in config.json; Archway forwards `/v1/messages` natively so
thinking blocks and tool calls pass through without conversion. See the Anthropic
API section above for the Claude Code environment variables.

## Failure handling

| Upstream result | Action |
|---|---|
| 2xx with first byte | Serve it. Fallback is no longer possible after this point |
| 2xx but no bytes, or first-byte timeout | Counts as failure, try next |
| 429 | Key cools down (Retry-After, default 30s), next key. Does not touch the breaker |
| 401, 403 | Key cools down for 10 minutes, next key |
| 404 | Model locked out for 5 minutes, next target |
| 5xx, timeout, connection error | Breaker failure, retry, then next target |
| Other 4xx | Passed through to the client unchanged (the request is at fault) |

When every target fails the client gets a 503 with an OpenAI-style error body.

## Quick start

```bash
cp config.example.json config.json
export GROQ_API_KEY_1=...  OPENROUTER_API_KEY=...
go build -o archway ./cmd/archway
./archway check
./archway keys create -name hermes      # prints the key once
./archway serve
```

Point Hermes (or any OpenAI client) at it:

```
base_url = http://127.0.0.1:8787/v1
api_key  = lr-...            # the key from `keys create`
model    = hermes            # a combo name
```

Other commands: `keys list`, `keys revoke ID` (flags go before the ID), `check`.
Keys created by the CLI are picked up by a running server without a restart.

## Install and run anywhere

Archway is one static binary with no runtime dependencies.

**Linux and macOS**

```bash
ARCHWAY_REPO=owner/archway sh scripts/install.sh --service
```

**Windows (PowerShell)**

```powershell
$env:ARCHWAY_REPO = "owner/archway"; .\scripts\install.ps1 -Service
```

Both download the release for your system, check its SHA-256 and refuse a mismatch, install the binary (`~/.local/bin` or `%LOCALAPPDATA%\Archway\bin`), run `archway setup`, and with the service flag start Archway at login. Use `--from-dir DIR` (`-FromDir`) to install from an archive you already have. `ARCHWAY_REPO` is the GitHub repository that publishes your releases.

**What `archway setup` does.** It creates a folder (`~/.config/archway`, `~/Library/Application Support/archway` or `%AppData%\archway`) holding `config.json`, a private `archway.env` with a fresh admin token and master key, and the data directory. It never overwrites anything, so it is safe to re-run. After that `archway serve` needs no flags: it finds the config, loads the env file (real environment variables win) and binds to loopback.

**Start at login.** `archway service install` registers a systemd user service on Linux, a launchd agent on macOS or a Task Scheduler task on Windows. `archway service status` and `archway service uninstall` do what they say and leave your config and data alone. On Linux, run `loginctl enable-linger $USER` to keep it running when you are logged out.

**From source.** `make build` then `./archway setup`, or `make release VERSION=v0.9.0` to build every platform into `dist/` with checksums. A GitHub release workflow is not yet in this repo; add `.github/workflows/release.yml` to publish archives and a multi-arch image on ghcr.io when you set `ARCHWAY_REPO`.

**Docker.** Set `"listen": "0.0.0.0:8787"` and `"data_dir": "/state"` in `config.json`, put provider keys in `.env`, then `docker compose up -d` and create a client key with `docker compose exec archway /archway keys create -name hermes -config /config.json`. The image is distroless and runs as a non-root user.

**Tested and untested.** Setup, the env file, config lookup, the generated service files and all Go unit tests are tested with `go test -race`. Starting the service itself (systemd, launchd, Task Scheduler), the PowerShell install script, the macOS and Windows binaries, the release workflow and the Docker image have not been run, because the build sandbox has no systemd, macOS, Windows, GitHub Actions or Docker daemon.

## Safe defaults

- Auth cannot be disabled. With no client keys, every `/v1` request is rejected.
- Listens on `127.0.0.1` by default; a warning is logged for non-loopback binds.
- Provider keys come from environment variables, never from the config file.
- Data directory is created 0700, key and log files 0600.
- The client key is never forwarded upstream.

## Layout

```
cmd/archway        CLI: serve, check, keys create|list|revoke, doctor, launch,
                   ping, stats, update, service, setup, version
internal/config      JSON config, validation, env key resolution
internal/auth        client keys (hashed)
internal/adapter     Adapter interface + OpenAI-compatible, Anthropic and Responses
internal/router      combos, strategies, breaker, key pool, limiter, dispatch,
                     auto combos, latency tracker
internal/api         HTTP handlers: chat/completions, responses, messages,
                     count_tokens, models, usage tap
internal/store       Store interface + JSONL request log, summaries, hourly series
internal/anthropic   Anthropic Messages <-> OpenAI translation (incl. streaming)
internal/admin       dashboard (embedded web/) and admin JSON API
internal/managed     UI-managed providers and combos, AES-GCM key vault, presets
internal/budget      daily/monthly USD caps, per-key and per-combo caps, warnings
internal/discover    detects Ollama, LM Studio and llama.cpp on this computer
```

## Honest limits of this scaffold

- Standard library only. The build sandbox could not reach the Go module proxy,
  so there is no SQLite and no YAML. `store.Store` is the seam: add a
  `modernc.org/sqlite` implementation (pure Go, no cgo) and swap it in `main.go`.
  Config is JSON for the same reason; YAML is a small change in `config.Load`.
- Breaker, cooldown and lockout state is in memory and resets on restart.
- Inbound formats: OpenAI chat completions, OpenAI Responses API, Anthropic Messages,
  and Gemini `generateContent`. Images/audio passthrough and provider-side Anthropic
  adapters are later phases.
- If an upstream stream dies after the first byte, the router cannot switch
  targets. It sends a final SSE error event and ends the stream.

## Tests

```bash
make test        # go vet + go test -race
```

Provider failures are simulated with `httptest` servers. The phase 2 exit check
is covered by `TestProviderKilledMidSession`: a provider is shut down mid-session
and later requests succeed on the next target with no error returned.

## Archway AI workspace preview (M1)

The original Archway desktop-style workspace is available as a separate
browser-hosted, local-only bridge to the existing Go gateway. No native
desktop installer is required to run the browser preview. History is session-only
by default, with opt-in encrypted local persistence. Separate native desktop
preview packages are built below.

```sh
# Terminal 1: existing gateway, with your config and provider keys
go run ./cmd/archway serve -config config.json
# Terminal 2: workspace (open the printed loopback URL)
go run ./cmd/archway-desktop -gateway http://127.0.0.1:8787
```

Use a gateway **client key** to connect, select a route and stream text
chat. The workspace keeps client credentials in tab memory. To enable encrypted
history, start with `-history-file /private/path/archway-history.json`, open the
full printed URL (including its fragment), and unlock History & privacy using a
unique passphrase. Gateway logging and provider policies still apply.

The Models dialog shows route capability and execution metadata and offers
provider management using a separate gateway admin token. Managed provider
keys use the existing gateway vault (requires `ARCHWAY_MASTER_KEY`). See
[Milestone 1 architecture](docs/MILESTONE_1.md).


### Native Archway AI desktop preview

The optional Electron host uses the existing embedded workspace, not a
replacement gateway. Package on the matching platform:

```sh
python scripts/package-desktop.py
python scripts/verify-desktop.py dist/desktop
```

The desktop can attach to an existing loopback gateway or start a selected
gateway config as an owned process, enforce a verified local-only chat policy,
and opt in to OS-protected client-key storage where supported. Linux .deb,
macOS DMG and Windows portable/PowerShell installation previews are separate
from the original Go release archives. They are unsigned previews (macOS
ad-hoc only); production signing and platform acceptance are pending.
See [M1 desktop architecture and security](docs/MILESTONE_1.md).

## Local runtime management (M2 preview)

Use `archway runtime help` to discover local runtime diagnostics, installed and
running model inventories, and explicitly confirmed model downloads/deletion.
This operator CLI requires an already running Ollama daemon; it does not
install one, change the workspace UI, or guarantee offline execution.
Use `archway runtime hardware` and `archway runtime fit -size-bytes 4294967296`
for best-effort host capacity and model-fit estimates. The authenticated
workspace runtime API is opt-in via `archway serve -ollama-endpoint URL`.
For llama.cpp or LM Studio use `archway runtime status -runtime llamacpp`
or `archway runtime status -runtime lmstudio`. These adapters expose observed
catalogs and available inventory, not universal lifecycle mutations.
Use `archway runtime scan -directory DIR`, `inspect -file MODEL.gguf`,
`hash -file PATH`, or `verify -file PATH -sha256 HEX` for local discovery,
metadata inspection and file integrity checks without loading a model.
See [M2 runtime management](docs/MILESTONE_2.md) for usage and limitations.

## Knowledge workspace (M3 preview)

Start with `archway knowledge help` for an opt-in encrypted local document
store, TXT/Markdown/CSV ingestion and citation-ready chunk ranges.
Explicit `knowledge index` and `knowledge search` commands now support
local-first embeddings, authenticated encrypted vector records and bounded
cosine retrieval; cloud embeddings require explicit per-call consent.
The `knowledge ask` command uses protected gateway routes for single-turn
source-grounded chat with verified quote ranges, hybrid/lexical retrieval
and separate cloud consent. Offline labeled lexical evaluation is available. See
[M3 knowledge workspace](docs/MILESTONE_3.md) for commands and limitations.

## MCP tool intelligence (M4 preview)

`archway mcp help` provides an operator-only local stdio MCP client with
a reviewed server registry, executable SHA-256 pins, explicit plan approval,
tool allowlists, bounded one-shot process execution and metadata-only audit.
Not an OS sandbox; only trusted servers are supported. See
[M4 MCP tool intelligence](docs/MILESTONE_4.md).

The M4 `archway agent help` preview adds bounded operator-mediated
multi-turn native tool calling and explicit JSON decision mode over
protected gateway routes, with separate approval of tool calls and result
disclosure. See [M4 architecture and limitations](docs/MILESTONE_4.md).

The encrypted `archway agent workspace help` preview adds custom profiles,
operator-authored memory, reusable multi-stage workflows and durable
stage-boundary resume with explicit reconciliation of interrupted jobs.
See [M4 workspace examples](docs/MILESTONE_4.md).

## Unified intelligence (M5 preview)

`archway intelligence help` adds metadata-only task-aware route planning
and protected chat, lexical document Q&A and interactive MCP agent dispatch.
Explicit candidate routes and cloud consent are required; no automatic
cross-route retry. See [M5 routing architecture](docs/MILESTONE_5.md).

`archway intelligence collaborate help` adds independently answered
multi-route comparison, optional critique/synthesis and explicit review of
each outgoing payload. `archway intelligence contextual help` uses one
model with selected encrypted profile memory and local lexical document
context. No automatic cloud sharing or durable memory extraction. See
[M5 collaboration and contextual intelligence](docs/MILESTONE_5.md).

`archway intelligence productivity list` and `productivity run` add reviewed
text templates and bounded PNG/JPEG image analysis through protected routes.
The existing workspace includes a session-only Productivity dialog with
explicit preview/confirmation and separate cloud-image consent. See
[M5 media and productivity limits](docs/MILESTONE_5.md#b05b06--multimodal-intelligence-and-productivity-workspace).
