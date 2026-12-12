# Archway — Product Build Todo List

Generated from analysis of the repo, README.md, docs/PARITY.md, COMPACTION.md,
and all source under `internal/`, `cmd/`, `admin/web/`.

## Product position

Archway is a single-static-binary OpenAI-compatible LLM gateway/router in Go
(stdlib only), aimed at Hermes and other agents on free-tier providers, with
DeepSeek and Claude Code support. It leads on failure-honesty (attempt trail,
rate-limit headers, breaker/cooldown/lockout state) and trails on API surface
and client-setup breadth versus Free Claude Code, OmniRoute, VansRouter, Manifest.

Reference doc: docs/PARITY.md (mirror of a Claude Doc artifact). Keep both in
sync when statuses change.

## How to read this list

- `P0` = ship before anything else (unblocks users / closes parity gaps)
- `P1` = next tier of customer-facing features
- `P2` = polish / distribution / deeper integrations
- Each item has: what to build, where (files/packages), acceptance criteria,
  and blocked-by notes.

---

## Phase A — Core proxy (DONE, v0.1-v0.2)

| # | Item | Status |
|---|------|--------|
| A1 | `POST /v1/chat/completions` with SSE streaming passthrough | Done |
| A2 | `GET /v1/models` listing combos | Done |
| A3 | OpenAI-compatible adapter (Groq, OpenRouter, Ollama, Together, Cerebras, ...) | Done |
| A4 | Client keys (SHA-256 hashes only, `lr-` prefix, per-key combo allow-list) | Done |
| A5 | Request log (metadata only) | Done |

## Phase B — Resilience (DONE, v0.3-v0.6)

| # | Item | Status |
|---|------|--------|
| B1 | Combos: ordered target lists addressed by `model` field | Done |
| B2 | Strategies: priority, last-good | Done |
| B3 | Numbered provider keys (`key_envs`), key 1 first, next key on cooldown | Done |
| B4 | Retries with backoff, per-provider RPM and concurrency limits (non-blocking) | Done |
| B5 | Circuit breaker per provider with half-open probe | Done |
| B6 | Model lockout 5 min on upstream 404 | Done |
| B7 | `provider/model` ad hoc one-target combo | Done |
| B8 | Strategies: round-robin, weighted, cost-optimized, headroom | Done |
| B9 | Auto combos `auto` (headroom) and `auto/cheap` (cheapest) | Done |
| B10 | Rate-limit header parsing (`x-ratelimit-*`), key cooldown until reset | Done |
| B11 | Daily quota per provider (requests + tokens, UTC reset) | Done |
| B12 | Admin UI: Overview, Providers, Combos, Client keys, Requests, Playground, Connect | Done |
| B13 | Encrypted provider-key vault (AES-256-GCM, `ARCHWAY_MASTER_KEY`, `data/managed.json`) | Done |
| B14 | Hot config reload via UI (provider/combo add/edit/delete, no restart) | Done |
| B15 | Budgets: global daily/monthly USD caps, HTTP 402 | Done |
| B16 | Anthropic Messages `/v1/messages` + `count_tokens` translation layer | Done |
| B17 | CLI: setup, serve, service, doctor, update, launch, check, keygen, ping, stats, keys, version | Done |

---

## Phase B+ — Parity gaps to close first (P0)

These are the items explicitly marked `[ ]` or `[~]` in docs/PARITY.md Phase 1
and Phase 2, plus the open-work list in COMPACTION.md section 6.

### P0-1. Anthropic upstream adapter (native /v1/messages forwarding) — DONE

**Status:** Done. A provider with `type: anthropic` and an Anthropic base URL
receives `/v1/messages` requests unchanged (tools, thinking blocks pass through).
OpenAI-format clients still work on OpenAI-type providers. Mixed combos fall back
from OpenAI targets to Anthropic targets.

**Files:**
- `internal/config/config.go` — `Provider.Type` accepts `anthropic` (`config.go:28`, `:184`)
- `internal/adapter/adapter.go` — `KindAnthropic` + `NewAnthropic()` posts to `/v1/messages` with `x-api-key` (`adapter.go:22`, `:84-105`)
- `internal/router/router.go` — `Provider.Kind`, `DispatchPayload` picks body by provider kind, `AcceptsKind`, `TargetKind` (`router.go:49`, `:129-132`, `:359-367`, `:247-260`, `:287`)
- `internal/api/messages.go` — when target is Anthropic-type, forwards the raw body; native responses pass through unconverted (`messages.go:40-53`, `:102-117`)

**Acceptance:** all met. A raw-body passthrough test is `TestMessagesNativeProviderPassesRequestAndResponseThrough` in `internal/api/native_test.go`.

**Blocked by:** none

---

### P0-2. OpenAI Responses API (`/v1/responses`) — DONE

**Status:** Done. `POST /v1/responses` (streaming and non-streaming) returns an
OpenAI-style Responses API shape and works through fallback/combos like
chat/completions.

**Files:**
- `internal/api/api.go` — `POST /v1/responses` handler (`api.go:43`, `:233-268`)
- `internal/adapter/adapter.go` — OpenAI adapter posts to `/responses` when Kind is Responses (`adapter.go:48-49`, `:68-79`)
- `internal/api/usage.go` — usage tap reads `input_tokens`/`output_tokens` from Responses events (`usage.go:30-35`, `:47-93`)

**Acceptance:** all met. Tests: `TestResponsesProxiesToResponsesPath`, `TestResponsesStreamsAndReadsUsage`, `TestResponsesRejectsBadRequests` in `internal/api/responses_test.go`.

**Blocked by:** none

---

### P0-3. Aliases editable in the UI — DONE

**Status:** Done. Create/edit/delete aliases from the UI, persisted to
`data/managed.json`. Alias matching order: exact names first, then longest pattern.
Reload applies alias changes without restart. Config.json aliases stay read-only;
UI and file entries cannot share a name.

**Files:**
- `internal/config/config.go` — `Config.Aliases` already exists (`config.go:118`)
- `internal/managed/managed.go` — alias CRUD (`managed.go:372-390`, `:415-426`)
- `internal/admin/admin.go` — `GET/POST /admin/api/aliases` (`admin.go:72-73`, `:399-427`)
- `internal/admin/web/app.js` — alias editor in Combos page (`app.js:553-584`)

**Acceptance:** all met.

**Blocked by:** none

---

### P0-4. Budgets: per client key & per combo, free-target failover, 80% warning, UI editing — DONE

**Status:** Done. Caps per client key and per combo configurable in config.json
and UI. On cap reached for a paid target, the router falls to a free target if
one exists; otherwise HTTP 402. 80% spend warning shown on the Overview. UI can
edit all budget caps.

**Files:**
- `internal/budget/budget.go` — per-key and per-combo checks, `Warning()` with `WarningPct`, `Spend()`/`spendAll()` (`budget.go:19-217`)
- `internal/api/api.go` — `chat`/`messages`/`responses` check per-key and per-combo caps; `HasFreeTarget` drives `SkipPriced` (`api.go:53-75`, `:151-159`, `:259`)
- `internal/router/router.go` — `Cost` (`router.go:217-222`), `Priced` (`:225-230`), `HasFreeTarget` (`:234-245`)
- `internal/admin/admin.go` — `GET/PUT /admin/api/budget` (`admin.go:74-75`, `:429-453`)
- `internal/admin/web/app.js` — budget editor on Overview (`app.js:168-219`)

**Acceptance:** all met. Global caps covered by `TestDailyAndMonthlyCaps` and `TestCacheExpiresAndNewDayResets` in `internal/budget/budget_test.go`; per-key/combo caps and warnings need tests (see Phase F).

**Blocked by:** P0-3 (UI patterns) — resolved.

---

### P0-5. `auto/fast` (latency tracking) and `auto/coding` — DONE

**Status:** Done. `auto/fast` routes to the target with best recent rolling
latency; `auto/coding` prefers coding-capable models first (tag `coding` or
model name containing `code`). Both fall back normally when the first choice
fails.

**Files:**
- `internal/router/latency.go` — rolling average latency tracker (`latency.go`)
- `internal/router/router.go` — `latencyOf`, `auto/fast`, `auto/coding` in `ComboNames`/`autoCombo` (`router.go:193`, `:204-236`, `:264-267`)
- `internal/router/strategies.go` — `Fast`, `Coding`, `newStrategy` (`strategies.go:59-97`, `:148-175`)
- `internal/config/config.go` — optional `tags` on `config.Target` (`config.go:18-21`)
- `internal/api/api.go` — `/v1/models` lists combos including the four auto combos (`api.go:104-119`, `router.go:193`)

**Acceptance:** all met. Ordering tests for `Fast`/`Coding` strategies and latency tracking are still missing (see Phase F).

**Blocked by:** none (built on existing auto-combo code)

---

### P0-6. One-click client setup on Connect page; free-tier tracker page

**Status:** split.

Free-tier tracker page — DONE. Lists each provider's documented free-tier limits
next to today's usage, with an active/not-added status and a source link.
Backend: `internal/managed/freetiers.go` (23 presets), `internal/admin/admin.go`
`GET /admin/api/freetiers` (`admin.go:457-472`). Frontend:
`internal/admin/web/app.js` `pages.freetiers` (`app.js:741-766`). Still needed:
a nav link on the Connect/overview page so it is reachable without typing a hash.

One-click client setup — OPEN. Connect page currently emits copy-paste snippets
(`app.js:723-737`) but has no "Set up Claude Code"/"Set up Codex" action that
writes config. Follow FCC/VansRouter: a button that emits env vars or a config
snippet the user can paste.

**Files:**
- `internal/admin/web/app.js` — Connect page snippets (`app.js:723-737`), Free tiers page (`app.js:741-766`)
- `internal/admin/admin.go` — `GET /admin/api/freetiers` (`admin.go:76`, `:457-472`)
- `internal/managed/freetiers.go` — free-tier preset list (`freetiers.go`)

**Blocked by:** none

---

## Phase C — Depth (P1)

From PARITY Phase 3 and COMPACTION section 6, item 7.

| # | Item | Files |
|---|------|-------|
| C1 | Reasoning effort per combo / per target (off, low, medium, high) | `config.Target`, `api.chat`, adapter |
| C2 | Optional token trimming with per-request bypass header | `internal/api/`, adapter |
| C3 | Embeddings, images, audio passthrough | `internal/adapter/`, `api.go` |
| C4 | Gemini `generateContent` API | new adapter or provider type |
| C5 | Opt-in request body logs (off by default, retention, redaction) | `internal/store/`, `api.go` |
| C6 | More presets from free-LLM list with known limits | `internal/managed/presets.go` — DONE, 23 presets with notes |

**Acceptance:** each is independently shippable; none block the others.

**Blocked by:** C5 needs module access if it changes storage format; otherwise
none.

---

## Phase D — Store & persistence (P1/P2)

### D1. SQLite store (needs module proxy access)

**Why:** COMPACTION hard constraint — `modernc.org/sqlite` is pure Go, no cgo,
but the sandbox cannot reach proxy.golang.org. Must be added on a machine with
module access.

**Files:**
- `internal/store/store.go` — `SQLite` implementation of `Store` interface
- `cmd/archway/main.go` — swap in `store.OpenSQLite` (flag or env)

**Acceptance:**
- Request log survives restarts in SQLite instead of JSONL
- `stats`, `admin` overview, budget spend all read from SQLite
- JSONL remains as fallback when SQLite unavailable

**Blocked by:** module proxy access (user-side task)

---

## Phase E — Install & distribution (P2)

From COMPACTION section 6, item 8, and PARITY "Install and distribution".

| # | Item | Status | Files |
|---|------|--------|-------|
| E1 | `archway setup` | Done | `cmd/archway/install.go` |
| E2 | Config lookup (`-config`, `ARCHWAY_CONFIG`, `./config.json`, setup folder) | Done | `cmd/archway/install.go`, `cmd/archway/main.go` |
| E3 | `archway version` (stamped at release build) | Done | `cmd/archway/install.go` (`main.version`) |
| E4 | `archway service install|uninstall|status` (systemd/launchd/Task Scheduler) | File gen tested; starting not | `cmd/archway/install.go` |
| E5 | `scripts/install.sh` (tested incl. checksum mismatch) | Done | `scripts/install.sh` |
| E6 | `scripts/install.ps1` (not run, no PowerShell) | Not tested | `scripts/install.ps1` |
| E7 | `scripts/build-release.sh` (6 targets + checksums, tested) | Done | `scripts/build-release.sh` |
| E8 | `.github/workflows/release.yml` (publishes binaries + multi-arch ghcr image) | Not present | — |
| E9 | `archway update` (checksum-verified self-replace; not vs GitHub) | Done | `cmd/archway/update.go` |
| E10 | `archway launch` (end-to-end with stand-in; not real clients) | Done | `cmd/archway/launch.go` |
| E11 | Package managers: Homebrew tap, Scoop bucket, `.deb` | Not started | — |
| E12 | Code signing (Windows/macOS) | Not started | — |

**User-side tasks (not code):**
- Set a real `ARCHWAY_REPO=owner/archway`
- Run `docker compose up --build` once (`Dockerfile`, `docker-compose.yml` exist)
- Run `archway ping` then a live Hermes session with real provider keys
- Build Windows/macOS binaries (they compile only in the sandbox)

---

## Phase F — Testing & quality (ongoing)

| # | Item | Files |
|---|------|-------|
| F1 | `gofmt -l . ; go vet ./... && go test -race -count=1 ./...` (green) | all |
| F2 | Cross-compile smoke: linux/amd64, windows/amd64, darwin/arm64 | `cmd/archway` |
| F3 | Provider-failure simulation with `httptest` servers (already done; extend to new adapters) | `*_test.go` |
| F4 | Playwright browser checks against fake providers (admin UI flows) | `admin/web/`, scripts |
| F5 | Add tests for P0-1..P0-6 as they are built | `*_test.go` |

---

## Suggested build order (start next step / start all)

P0-1 through P0-5 are done. Remaining, in suggested order:

1. **Free-tier tracker nav link** — add the Free tiers page to the admin nav
   so it is reachable without typing a hash (`internal/admin/web/index.html`).
2. **One-click client setup on Connect page** — "Set up Claude Code / Codex /
   Hermes / Cline" buttons that emit env vars or a config snippet
   (`internal/admin/web/app.js`).
3. **Missing tests** — per-key/combo budget caps, `fast`/`coding` ordering,
   alias CRUD API, admin auth, SQLite-free rotation (Phase F).
4. **Phase C depth items** (pick any order): reasoning effort, token trimming,
   embeddings/images/audio passthrough, Gemini `generateContent`, opt-in body
   logs, more presets.
5. **D1 SQLite store** — on a machine with module access.
6. **Phase E distribution** — code signing, package managers (Homebrew/Scoop/.deb),
   real Docker/GitHub release run.

## Notes from the codebase (gotchas)

- `check` is a CLI command name — do not name a Go type `check` in `cmd/archway`.
- Use `os.Exit` only after deferred cleanup (the `launch` router leak was this).
- Sort ties must be broken explicitly or UI lists jump between refreshes.
- `Target` is used as a map key and now carries `Weight`, so a weight edit
  resets that target's lockout.
- Initialise JSON slices non-nil or the UI gets `null`.
- Client keys are checked against the name the client sent, not the resolved
  combo or alias.
- Never `rm -rf` a path built from `$HOME` or an unset variable.
- No external Go modules; stdlib only. SQLite deferred until module access.

## Honest limits (not tested anywhere)

Starting a real systemd/launchd/Task Scheduler service; `install.ps1`; GitHub
Actions release workflow; Docker image build; Windows and macOS binaries
(compile only); `archway update` against GitHub; `launch` against real Claude
Code/aider/codex/hermes/opencode (only a stand-in script); anything with real
provider keys including the live Hermes run.
