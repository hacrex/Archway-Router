# Archway: project handoff (compaction file)

Written 2026-12-10 at v0.10. Read this first when resuming. It replaces the chat history.

## 1. What this is

Kashvit (Cloud and DevOps engineer, India) is building **Archway**, his own LLM router and gateway in Go, aimed at Hermes and other agents on free tiers, with DeepSeek support and Claude Code support. Goals he stated: hostable in Docker, installable on Windows, Linux and macOS like Free Claude Code (FCC), all FCC features, "great UIUX" and later "modern UIUX (unslop AI)". Reference tools compared: Free Claude Code, OmniRoute, VansRouter, Manifest.

Working style: he says "start next step" or "start all" and expects me to build, test and deliver an archive each time. Do not use em dashes in anything written (README, docs, replies). Keep replies short and honest about what was not tested.

## 2. Where things are

- Source: `/home/claude/archway` (module `github.com/example/archway`, Go 1.24, **stdlib only**).
- Archives: `/home/claude/archway-v0.N.tar.gz`, latest `archway-v0.10.tar.gz`. Rebuild with `cd /home/claude && tar czf archway-vX.tar.gz archway` after removing stray `serve.log`.
- Shared roadmap doc (Claude Doc): https://claude.ai/artifact/RNVpvJYQGY6p1DQLpw3Gtg (id `c55bb637-3d4a-4bcd-8b6a-f525d9944721`, body node `8b85c26a-2b69`). Mirror of it: `docs/PARITY.md`. Keep both in sync when statuses change.
- Earlier architecture doc exists as a separate Claude Doc made at the start (not needed for coding).
- Memory file `/areas/llm-router.md` holds the product name and goals.

## 3. Hard constraints and decisions

- **No external Go modules.** proxy.golang.org is blocked in the sandbox. Do not route around it. SQLite is deferred until a build on the user's machine.
- Fonts: the admin CSP is `default-src 'none'; script-src 'self'; style-src 'self'`. No inline scripts or styles, no web fonts, no CDN. Bar widths are set through the CSSOM. All dynamic text uses `textContent` through the `h()` builder, never `innerHTML`.
- Safe defaults: auth always on, loopback bind, client keys stored as SHA-256 hashes with `lr-` prefix, request log holds metadata only (never prompts, headers or keys), files 0600 and dirs 0700.
- Provider keys saved from the UI are encrypted AES-256-GCM (AAD is the provider name) with `ARCHWAY_MASTER_KEY`. config.json entries are read-only in the UI; UI and file names cannot collide.
- Circuit breaker counts 5xx, timeouts and empty streams only. 429 is neutral. Fallback happens only before the first byte.
- Skipped on purpose: subscription OAuth piggybacking (ToS risk), Discord/Telegram/voice, MCP/A2A, cloud sync.

## 4. Architecture (packages under `internal/`)

| Package | Role |
| --- | --- |
| `config` | config.json: providers, combos (strategy, target weight), pricing, aliases, budget, breaker. Validation. |
| `router` | Dispatch, fallback, key pools with cooldown, limiter, breaker, model lockout, daily quota, rate-limit header tracking, provider health state, strategies (`priority`, `last-good`, `round-robin`, `weighted`, `cost-optimized`, `headroom`), `auto` and `auto/cheap`, aliases (glob). `Reload` hot-swaps config and keeps state. |
| `adapter` | OpenAI-compatible upstream only, plus `/models` listing. |
| `anthropic` | Anthropic Messages to OpenAI translation and back, streaming converter. |
| `api` | `/v1/chat/completions`, `/v1/messages`, `count_tokens`, `/v1/models`, `/healthz`, client-key auth, usage tap, budget check (HTTP 402). |
| `auth` | Client keys file, create, list, revoke. |
| `store` | JSONL request log, summaries, hourly series, per-key usage, error classes (ok, client, provider). |
| `managed` | UI-managed providers and combos in `data/managed.json`, encrypted keys, presets. |
| `admin` | Admin API and embedded UI in `admin/web` (`index.html`, `style.css`, `app.js`). |
| `budget` | Daily and monthly USD cap computed from the log. |
| `discover` | Detects Ollama, LM Studio, llama.cpp. |

CLI in `cmd/archway`: `setup`, `serve`, `service install|uninstall|status`, `doctor [-live]`, `update`, `launch CLIENT`, `check`, `keygen`, `ping`, `stats`, `keys create|list|revoke`, `version`. Config lookup: `-config`, then `ARCHWAY_CONFIG`, then `./config.json`, then the per-user folder (`ARCHWAY_HOME` overrides it). `archway.env` next to the config is loaded and real env vars win.

Scripts: `scripts/install.sh`, `scripts/install.ps1`, `scripts/build-release.sh`. CI: `.github/workflows/release.yml`. Docker: `Dockerfile` (distroless), `docker-compose.yml`.

## 4a. UI design (v0.7)

Ink-navy side rail, cool canvas, one cobalt accent, no card grid. Status is a dot plus words. Signature element: **routes**, each combo drawn as a path of stops coloured by live state, and a hop-by-hop timeline in Requests details. Tables become cards under 760px. Skip link, `aria-current`, focus moves to content on navigation, auto refresh skips unchanged content and pauses while typing. The Requests page refreshes its list only, so filters keep focus.

## 5. Status

Done and tested (Go tests with `-race`, plus browser checks with Playwright against fake providers): everything listed in section 4, v0.1 to v0.10.

Written but **not run** anywhere: starting a real systemd, launchd or Task Scheduler service; `install.ps1`; the GitHub Actions workflow; the Docker image build; the Windows and macOS binaries (they compile only); `archway update` against GitHub; `launch` against the real Claude Code, aider, codex, hermes or opencode (only a stand-in script was used); anything with real provider keys, including the live Hermes run.

## 6. Open work, in suggested order

1. **Anthropic upstream adapter.** Forward `/v1/messages` natively to providers with an Anthropic endpoint (DeepSeek, custom) so tool calls and thinking blocks pass through. Needs the router to carry a request in either format.
2. **OpenAI Responses API** (`/v1/responses`).
3. Aliases editable in the UI (today config.json only).
4. Budgets: per client key and per combo, switch to free targets instead of refusing, warning at 80%, UI editing.
5. `auto/fast` (needs latency tracking) and `auto/coding`.
6. One-click client setup on the Connect page; free-tier tracker page.
7. Reasoning effort per combo or target; optional token trimming; embeddings, images, audio passthrough; Gemini generateContent API; opt-in request body logs; more presets.
8. Distribution: code signing, Homebrew, Scoop, `.deb`.
9. SQLite store (needs module access on the user's machine).

User-side tasks: set a real `ARCHWAY_REPO`, run `docker compose up --build` once, run `archway ping` then a live Hermes session with real keys.

## 7. How to work on it

```bash
cd /home/claude/archway
gofmt -l . ; go vet ./... && go test -race -count=1 ./...
for t in linux/amd64 windows/amd64 darwin/arm64; do GOOS=${t%/*} GOARCH=${t#*/} go build -o /dev/null ./cmd/archway && echo ok $t; done
```

Smoke test pattern used so far: a Python fake provider on two ports (one always returns 429, one answers), a config with a combo over both, `archway serve`, curl or Playwright against it. Playwright: `NODE_PATH=$(npm root -g) node script.js`. Screenshots go in the session scratchpad.

Gotchas learned:
- `check` is a CLI command name, so do not name a Go type `check` in `cmd/archway`.
- Use `os.Exit` only after deferred cleanup (the `launch` router leak was this).
- Sort ties must be broken explicitly or UI lists jump between refreshes.
- `Target` is used as a map key, and now carries `Weight`, so a weight edit resets that target's lockout.
- Initialise JSON slices non-nil or the UI gets `null`.
- Client keys restricted to certain combos are checked against the name the client sent, not the resolved combo or alias.
- Never `rm -rf` a path built from `$HOME` or an unset variable; the safety check will block it.

## 8. Reference comparison (from READMEs, 2026-12-09)

FCC: 61 providers, 12 harness launchers, per-tier model mapping, reasoning effort per model, Discord/Telegram bots, voice, installer, doctor, update. OmniRoute: 375 providers, 20 strategies, auto combos, MCP and A2A, token compression, Responses API. VansRouter: OAuth subscription providers, 4 strategies, token savers, cloud sync. Manifest: 35 providers plus custom, cost limits, body logs, one-click deploy templates. Archway leads on failure handling quality, rate-limit header use, attempt trail, honest provider status and single static binary; it trails on API surface and client setup breadth.
