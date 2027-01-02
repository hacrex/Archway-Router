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
  plaintext token is shown once at creation time. Mutations use OS sidecar locking.
- **Opt-in provider network policy.** See [Network policy](docs/NETWORK_POLICY.md) for protected local-only/cloud-only/hybrid modes, client provider scopes and limitations.
- **Provider keys are encrypted.** UI-saved provider keys are encrypted with
  AES-256-GCM under `ARCHWAY_MASTER_KEY` (environment or user-controlled env file; never in the provider-key store). Losing the
  master key makes stored keys unreadable — back it up.
- **Metadata-only logs.** The request log never stores headers, keys, or message
  bodies unless you opt into `body_logs.enabled`, which stores redacted bodies
  (secret-looking keys are replaced with `[REDACTED]`). Key-name redaction does not detect all secrets. Protected execution suppresses request body logs.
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

- Archway is a single static binary with no runtime dependencies — no dynamic runtime-library dependency in the release executable; supply-chain risk still exists.
- Go runtime/standard library includes toolchain-vendored modules; no project external Go modules. See [License and provenance](docs/LICENSE_AND_PROVENANCE.md) for reviewed notices and release gates.
- The admin UI embeds all HTML/CSS/JS at compile time (`//go:embed`) — no
  external assets are loaded at runtime.

### Desktop preview trust boundary

The optional M1 desktop shell is a separately packaged Electron application.
It starts an isolated loopback bridge and may explicitly start/stop its own
gateway process. The renderer has no Node access and cannot navigate to
external content; privileged IPC verifies the originating main frame.
Client-key storage is opt-in, endpoint-bound and OS-protected where
available; insecure Linux fallback is refused. History uses separately
passphrase-encrypted snapshots. Desktop preview artifacts are not
production-signed. See [M1 desktop security and limitations](docs/MILESTONE_1.md).
