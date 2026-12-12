# Agent 5: Connect page one-click setup + free-tier tracker (P0-6)

## Mission Part A: One-click client setup on Connect page

### Scope
- `internal/admin/web/app.js` — Connect page: "Set up Claude Code" etc. that prints/exports env vars or a config snippet
- Clients: Claude Code, Codex, Hermes, Cline

### Acceptance criteria Part A
- Connect page generates copy-paste snippets for Claude Code, Codex, Hermes, Cline
- Snippets include base_url, API key, and model settings

## Mission Part B: Free-tier tracker page

### Scope
- `internal/admin/web/app.js` — new Free-tier tracker page (provider, limit, used today, reset at, headroom)
- `internal/admin/admin.go` — endpoints for tracker data (from store + quota)

### Acceptance criteria Part B
- Tracker page shows per-provider free-tier usage vs known limits
- Data comes from store + quota systems already in place
