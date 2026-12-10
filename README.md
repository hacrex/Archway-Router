# Archway

A small OpenAI-compatible LLM gateway written in Go. This scaffold covers roadmap
phases 1 and 2 from the architecture doc: the proxy core and the resilience layer.
It is built for Hermes and other agents that live on free-tier providers.

## What works

Phase 1, proxy core
- `POST /v1/chat/completions` with SSE streaming passthrough, flushed per read
- `GET /v1/models` listing your combos
- OpenAI-compatible adapter (Groq, OpenRouter, Ollama, Together, Cerebras, ...)
- Client keys, auth always on, SHA-256 hashes only on disk, per-key combo allow-list
- Request log (metadata only: no headers, keys or message content)

Phase 2, resilience
- Combos: ordered target lists, addressed by the `model` field
- Strategies: `priority` and `last-good`
- Numbered provider keys (`key_envs`), key 1 first, next key when one cools down
- Retries with backoff, per-provider RPM and concurrency limits (non-blocking: a full provider is skipped, not queued)
- Circuit breaker per provider, with half-open probe
- Model lockout for 5 minutes on upstream 404
- `provider/model` works as an ad hoc one-target combo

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
  JSON lines behind the `Store` interface) and reading provider rate-limit headers.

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
Providers, Combos, Client keys (create and revoke), Requests, Playground, and Connect
(copy-paste snippets for Hermes and Claude Code). It is a plain embedded page with no external assets, a strict
Content-Security-Policy, and every call needs the token.

### What the UI shows you (v0.6)

- **Attempt trail.** On the Requests page, Details shows every target tried for a request and why it moved on (for example `flaky/m: key 1 rate limited (429)` then `solid/m: ok`).
- **Honest provider status.** untested, healthy, degraded, rate limited, circuit open or probing, with the last error and last success. A provider nobody has called is "untested", not "healthy".
- **Client errors are separate.** A wrong model name or a bad request is counted as a client error and is left out of the success rate.
- **Model discovery.** The combo editor lists models from the provider's own `/models` endpoint, warns when a name is not in the list, and has a Test button per target so you can try it before saving.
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

Fallback always applies: a target that is locked out, over quota, circuit-open or failing is skipped whatever the strategy.

Two built-in models need no setup: `auto` (headroom order) and `auto/cheap` (cheapest first). Both use every target that appears in your combos.

`aliases` in config.json map a name a client insists on to a combo. `*` matches any run of characters, exact names win, then the longest pattern:

```json
"aliases": { "claude-opus-*": "smart", "claude-*haiku*": "fast" }
```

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

Spend comes from the request log and your `pricing` table, so only priced targets count and free tiers cost nothing. Once a cap is reached, requests get HTTP 402 `budget_exceeded` until 00:00 UTC (daily) or the 1st (monthly). The Overview page shows spend against each cap.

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

Not yet supported: DeepSeek's Anthropic-compatible endpoint
(`/anthropic`) and accepting Anthropic-format requests from clients such as
Claude Code. That is the Anthropic adapter planned for a later phase.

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
ARCHWAY_REPO=owner/archway sh install.sh --service
```

**Windows (PowerShell)**

```powershell
$env:ARCHWAY_REPO = "owner/archway"; .\install.ps1 -Service
```

Both download the release for your system, check its SHA-256 and refuse a mismatch, install the binary (`~/.local/bin` or `%LOCALAPPDATA%\Archway\bin`), run `archway setup`, and with the service flag start Archway at login. Use `--from-dir DIR` (`-FromDir`) to install from an archive you already have. `ARCHWAY_REPO` is the GitHub repository that publishes your releases.

**What `archway setup` does.** It creates a folder (`~/.config/archway`, `~/Library/Application Support/archway` or `%AppData%\archway`) holding `config.json`, a private `archway.env` with a fresh admin token and master key, and the data directory. It never overwrites anything, so it is safe to re-run. After that `archway serve` needs no flags: it finds the config, loads the env file (real environment variables win) and binds to loopback.

**Start at login.** `archway service install` registers a systemd user service on Linux, a launchd agent on macOS or a Task Scheduler task on Windows. `archway service status` and `archway service uninstall` do what they say and leave your config and data alone. On Linux, run `loginctl enable-linger $USER` to keep it running when you are logged out.

**From source.** `make build` then `./archway setup`, or `make release VERSION=v0.9.0` to build every platform into `dist/` with checksums. Pushing a `v*` tag runs `.github/workflows/release.yml`, which tests, builds the archives and publishes a GitHub release and a multi-arch image on ghcr.io.

**Docker.** Set `"listen": "0.0.0.0:8787"` and `"data_dir": "/state"` in `config.json`, put provider keys in `.env`, then `docker compose up -d` and create a client key with `docker compose exec archway /archway keys create -name hermes -config /config.json`. The image is distroless and runs as a non-root user.

**Tested and untested.** Setup, the env file, config lookup, the Linux install script (including a tampered checksum) and the generated service files are tested. Starting the service itself, the PowerShell script, the macOS and Windows binaries, the release workflow and the Docker image have not been run, because the build sandbox has no systemd, macOS, Windows, GitHub Actions or Docker daemon.

## Safe defaults

- Auth cannot be disabled. With no client keys, every `/v1` request is rejected.
- Listens on `127.0.0.1` by default; a warning is logged for non-loopback binds.
- Provider keys come from environment variables, never from the config file.
- Data directory is created 0700, key and log files 0600.
- The client key is never forwarded upstream.

## Layout

```
cmd/archway        CLI: serve, check, keys
internal/config      JSON config, validation, env key resolution
internal/auth        client keys (hashed)
internal/adapter     Adapter interface + OpenAI-compatible implementation
internal/router      combos, strategies, breaker, key pool, limiter, dispatch
internal/api         HTTP handlers, SSE copy
internal/store       Store interface + JSONL request log
internal/anthropic   Anthropic Messages <-> OpenAI translation (incl. streaming)
internal/admin       dashboard (embedded web/) and admin JSON API
internal/managed     UI-managed providers and combos, AES-GCM key vault, presets
```

## Honest limits of this scaffold

- Standard library only. The build sandbox could not reach the Go module proxy,
  so there is no SQLite and no YAML. `store.Store` is the seam: add a
  `modernc.org/sqlite` implementation (pure Go, no cgo) and swap it in `main.go`.
  Config is JSON for the same reason; YAML is a small change in `config.Load`.
- No token counts or cost in the log yet (phase 3). Streaming makes this need
  usage parsing of the final SSE chunk.
- Breaker, cooldown and lockout state is in memory and resets on restart.
- Inbound formats: OpenAI chat completions and Anthropic Messages. The OpenAI
  Responses API, Gemini format, provider-side Anthropic/Gemini adapters, UI editing of
  providers, and bots are later phases.
- If an upstream stream dies after the first byte, the router cannot switch
  targets. It sends a final SSE error event and ends the stream.

## Tests

```bash
make test        # go vet + go test -race
```

Provider failures are simulated with `httptest` servers. The phase 2 exit check
is covered by `TestProviderKilledMidSession`: a provider is shut down mid-session
and later requests succeed on the next target with no error returned.
