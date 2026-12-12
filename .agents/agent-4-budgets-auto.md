# Agent 4: Budgets per key/combo + auto/fast + auto/coding (P0-4, P0-5)

## Mission Part A: Budgets per client key & per combo, free-target failover, 80% warning, UI editing

### Scope
- `internal/budget/budget.go` — `Guard` gains per-key and per-combo checks; add `WarningAt(pct)` and `SpendByKey`/`SpendByCombo`
- `internal/api/api.go` — `chat`/`messages` check per-key and per-combo caps; on cap reached for a *paid* target, skip to next target if a free (unpriced) target exists; otherwise HTTP 402
- `internal/router/router.go` — `Cost` already exists; add `IsPriced(target)`
- `internal/admin/admin.go` — budget endpoints for per-key/combo caps
- `internal/admin/web/app.js` — budget editor on Overview / Keys / Combos

### Acceptance criteria Part A
- Cap per client key and per combo configurable in config.json and UI
- When a paid target would exceed a key/combo cap, router falls to a free target instead of refusing (if one exists)
- 80% spend warning shown on Overview
- UI can edit all budget caps

## Mission Part B: auto/fast (latency tracking) and auto/coding

### Scope
- `internal/router/router.go` — track per-target latency (rolling average); `auto/fast` = lowest-latency-first; `auto/coding` = prefer models known to be good at coding
- `internal/config/config.go` — optional `tags` on `config.Target` (e.g. `coding: true`)
- `internal/api/api.go` — `/v1/models` exposes `auto/fast`, `auto/coding`

### Acceptance criteria Part B
- `auto/fast` routes to the target with best recent latency
- `auto/coding` prefers coding-capable models first
- Both fall back normally when the first choice fails
