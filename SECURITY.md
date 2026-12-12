# Security Policy

## Supported Versions

| Version | Supported |
|---------|-----------|
| latest  | ✅        |

Only the latest release receives security updates.

## Reporting a Vulnerability

Email the maintainer or open a private GitHub security advisory. Do not disclose
vulnerabilities publicly until they have been addressed.

## Secure-by-default design

- **Auth always on.** With no client keys, every `/v1` request is rejected.
- **Loopback bind by default.** Archway listens on `127.0.0.1` unless you
  explicitly set `listen` to `0.0.0.0`. A warning is logged for non-loopback
  binds — put TLS in front if you expose it.
- **Client keys are hashed.** Only SHA-256 hashes are stored on disk; the
  plaintext token is shown once at creation time.
- **Provider keys are encrypted.** UI-saved provider keys are encrypted with
  AES-256-GCM under `ARCHWAY_MASTER_KEY` (env only, never on disk). Losing the
  master key makes stored keys unreadable — back it up.
- **Metadata-only logs.** The request log never stores headers, keys, or message
  bodies unless you opt into `body_logs.enabled`, which stores redacted bodies
  (secret-looking keys are replaced with `[REDACTED]`).
- **Strict admin CSP.** The admin UI has `default-src 'none'; script-src 'self';
  style-src 'self'` — no inline scripts, no CDN, no web fonts.
- **Admin token required.** Every admin API call needs `ARCHWAY_ADMIN_TOKEN`;
  guessing is slowed by a 300ms constant-time compare.

## Code signing

Windows and macOS release binaries are **unsigned**, so SmartScreen and
Gatekeeper will show a warning on first run. To eliminate this:

- Purchase a code-signing certificate (DigiCert, Sectigo, etc.).
- Sign with `signtool` (Windows) or `codesign` (macOS) in the release workflow.
- Publish the signing certificate fingerprint in `SECURITY.md` so users can
  verify.

## Architectural notes

- Archway is a single static binary with no runtime dependencies — no supply
  chain risk from shared libraries.
- All Go dependencies are stdlib-only. No external modules are pulled at build
  time, so `go build` is reproducible and auditable.
- The admin UI embeds all HTML/CSS/JS at compile time (`//go:embed`) — no
  external assets are loaded at runtime.
