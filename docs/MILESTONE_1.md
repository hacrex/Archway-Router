# Archway AI — Milestone 1: desktop workspace

**One workspace. Every model.**

Local intelligence. Cloud flexibility. Complete control.

## M1-B01/B02: initial architecture decision

M0 gateway (main commit 7975f95) remains the authoritative inference router,
provider configuration, client authentication, budget and egress policy.
M1 adds an independent workspace executable, not a second inference engine.
The initial browser-hosted prototype deliberately adds no Go module or npm
runtime dependencies and is not an installable native desktop application yet.

```text
Browser / future native webview
  └─ Embedded Archway workspace (HTML, CSS, JS)
       └─ archway-desktop: loopback-only Go HTTP bridge
            └─ archway serve: existing Go gateway (/v1 APIs)
                 ├─ Local engines (Ollama, llama.cpp, LM Studio)
                 └─ Cloud providers, according to gateway policy
```

The executable serves compiled-in assets on an ephemeral IPv4 loopback port
and forwards only an explicit allowlist of gateway routes. The configured
gateway must be a numeric HTTP loopback URL and explicit port. Gateway keys
are passed per request, not persisted. No arbitrary URL proxy, cross-origin
access, redirects, remote script/font assets, filesystem access or extra
provider credentials. All model-supplied text renders as text nodes. The
gateway still decides if a request may use a remote model; a loopback
gateway connection alone does not imply local-only inference.

Repository boundaries:

| Path | Purpose |
|---|---|
| `cmd/archway/` | Existing gateway and CLI (unchanged) |
| `internal/api/`, `internal/router/` | Existing HTTP and routing contracts (unchanged) |
| `cmd/archway-desktop/` | Workspace preview lifecycle |
| `internal/workspace/` | Allowlisted local bridge and security tests |
| `internal/workspace/web/` | Original workspace UI, streaming client, JS parser tests |
| `docs/MILESTONE_1.md` | Architecture and acceptance criteria |

This first tranche uses a browser shell as a reversible architecture choice.
A native OS webview shell will reuse the embedded UI and adapter contract.
Evaluate native webview options (including dependency/license review,
distribution, lifecycle, sandboxing, accessibility and platform support)
before introducing a Wails/Tauri/other binding. Do not import or duplicate
competitors' UI, branding, assets or source. Root Go module and gateway
release archives remain intact.

## Try the workspace

From the repository root, with the gateway configured and an existing
client key, run two terminals:

```sh
go run ./cmd/archway serve -config config.json
```

```sh
go run ./cmd/archway-desktop -gateway http://127.0.0.1:8787
```

Open the printed loopback URL, go to connection settings, and enter the
gateway client key. If necessary create one using the existing CLI:

```sh
go run ./cmd/archway keys create -config config.json -name workspace
```

Choose a gateway route/model and send a text message. The gateway determines
the actual target and responds with SSE. The desktop preview passes only
text conversation history, with max request bytes, frame/output limits and
an upstream time limit. Stop cancels the in-flight fetch. Invalid/truncated
streams display an interruption, not a synthetic success. For a strict
private configuration use the gateway's local-only policy and verify the
upstream itself performs local inference.

Do not paste a provider key or admin token into the workspace; it expects
the gateway client key. Close/reload the window to clear its in-memory key
and unlocked conversations. Encrypted history can be restored separately. Browser/OS extensions, clipboard, process memory,
gateway request logs and configured upstream policies are outside the
workspace's storage promise.

## Acceptance and tests

```sh
go test -race -count=1 ./...
go vet ./...
node --test internal/workspace/web/*.test.mjs
go build -o archway-desktop ./cmd/archway-desktop
```

- Loopback-only fixed upstream and host; cross-site request guard; rejected
  redirects; strict route/method allowlist; no unrelated forwarded headers.
- Stream incremental chunks with upstream cancellation on disconnect.
- Client/admin tokens are never persisted by the workspace; B04 optionally stores only encrypted conversation data.
- Text-only chat, in-session multiple conversations, model picker, stop,
  neutral routing label, connection dialog, theme switching, responsive layout.
- No tags, distribution, external provider provisioning, or native installer
  in this tranche. The B06 gateway source/license policy still applies;
  the new original workspace source uses the repository MIT license.

## Subsequent milestone backlog

| Batch | Scope | State |
|---|---|---|
| B01 | Workspace architecture and isolated Go bridge | Implemented preview |
| B02 | Original visual design, responsive workspace, theme | Implemented preview |
| B03 | Text chat, SSE, model routes, cancel, errors | Initial implementation |
| B04 | Opt-in persistent conversations, search, rename, export/delete, versioned encrypted storage | Implemented preview |
| B05 | Provider management, capability display, searchable model picker and BYOK through gateway | Implemented preview |
| B06 | Native shell lifecycle, privacy controls, OS key protection and local-only indicators | Implemented preview; platform validation pending |
| B07 | Native cross-platform builds/installers and signing/release validation | Linux package verified; Windows/macOS CI and production signing pending |

The prototype intentionally does not yet support file attachments, image
inputs, markdown rendering, tools, RAG, MCP or agents. Those require
separate bounded rendering/data and permission controls. Session transcript
history is volatile by default; B04 adds optional encrypted persistence. Native shell is added in B06; local model runtime management remains future work.

## M1-B04: encrypted local history

Default remains session-only; no history file is created unless explicitly enabled.
Use a directory accessible only to your OS account:

```sh
go run ./cmd/archway-desktop -gateway http://127.0.0.1:8787 -history-file "$HOME/.archway/workspace-history.json"
```

Open the complete printed workspace URL, including its fragment. This
random per-launch history access token is separate from the passphrase and
prevents other localhost origins/processes without the token from using
the history API. Treat the full URL as private. The token is not the
encryption key. Use History & privacy to enable/unlock, and enter a unique
strong passphrase (at least 12 characters). The browser derives a
non-extractable AES-256-GCM key with PBKDF2-SHA256 (600,000 iterations and a
random 128-bit salt); each snapshot uses a new random 96-bit nonce and
version-bound authenticated data. The bridge receives only a ciphertext
envelope. Neither the passphrase nor the client/admin/provider credentials
are included in the snapshot schema. Messages themselves could contain
sensitive user-entered text. No browser localStorage/IndexedDB persistence.

The Go bridge uses a bounded versioned envelope, stable cross-process
file lock, atomic temporary-file replacement with file sync, and revision
compare-and-swap. Stale updates fail rather than overwrite another window;
export unsaved work before locking/reopening. The file is created with
0600 permissions where supported; on Windows use a private user directory
with appropriate ACLs. There is no multi-user sharing or recovery password.
Unknown versions and damaged files are rejected without replacement. V1
is the initial history schema (there is no prior on-disk schema to migrate);
future migrations must authenticate/decrypt old data and never overwrite
unknown versions. Limit: 300 conversations, 120 messages per conversation,
8 MiB plaintext-scale snapshot; export and delete older conversations.

Chat data is saved on submit (including an interrupted marker), completion,
rename, model change and delete. A tab closed during an outstanding write
can lose the last update; check the visible save status. Search covers
titles and text in the unlocked workspace. Exports are deliberately
plaintext JSON after confirmation; deletion replaces the encrypted
snapshot but does not guarantee physical secure erasure, remove exports,
backup snapshots, or gateway logs. Lock clears visible/in-memory chat
state; it does not revoke gateway keys or protect against compromised
browser extensions, OS processes or memory inspection. Reopen after a
bridge restart using the new printed URL and the same history passphrase.

## M1-B05: model capabilities and provider management

The model picker lists client-key-authorized routes, searches route names,
and remembers the selected route per saved conversation. Model details
consume existing /v1/archway/capabilities, display effective features and
declared local/cloud/unknown/mixed execution, and avoid guessing from
model names. Local classification is not proof of private execution.
Eligible targets reflect gateway/key policy; a route can still be
unavailable or blocked at inference. Optional max_tokens is validated
and forwarded for strict-budget compatibility; default remains absent.

The management dialog requires the separately configured
ARCHWAY_ADMIN_TOKEN (never substitute a client or provider key).
It calls only gateway admin config, provider save, catalog discovery and
an additive create-only POST /admin/api/combos/{name}. Legacy PUT upserts
continue unchanged. The new POST is atomic within the existing manager
and refuses an existing name, including config-file combos. Use the
matching gateway build for new route creation; an older gateway continues
to serve chat and existing management calls but does not accept the new
POST. Config-file providers are read-only here; managed OpenAI-compatible
providers can be added/edited with their current quota settings retained.
Existing non-OpenAI providers are still usable via configured routes.
For provider keys, configure ARCHWAY_MASTER_KEY as documented in README;
gateway AES-GCM vault is authoritative. Blank keys preserve the existing
set, replacement replaces it, and removal is explicit. No secrets or key
hints are returned to the workspace editor; admin token is kept in tab
memory only while the dialog is open. Avoid concurrent provider edits
with other admin clients (the existing provider upsert is not versioned).
Catalog discovery is explicit and can contact configured cloud endpoints.
All traffic goes through gateway policy. New routes are single-target
priority; user-key permissions must allow them to appear in model picker.

Beyond B04/B05: native installers and OS credential protection (B06/B07), model
download/load/delete/runtime lifecycle, provider deletion, native
Anthropic/Gemini provider creation, advanced multi-target routing editor,
import of plaintext exports, or full migration/backup UI. Use existing
gateway admin/config for advanced routing and provider operations.

### Reproduce browser smoke

With Python Playwright installed separately and an available Chromium
executable, build both binaries and run the optional test against a local mock
provider (no live inference or remote providers):

```sh
go build -o /tmp/archway-gateway ./cmd/archway
go build -o /tmp/archway-workspace ./cmd/archway-desktop
python scripts/smoke-workspace-browser.py --gateway /tmp/archway-gateway --workspace /tmp/archway-workspace --browser /path/to/chromium
```

It verifies encrypted recovery after a workspace restart, incorrect passphrase
rejection, rename/search/export/delete, capability discovery, encrypted BYOK,
catalog lookup and route creation. Playwright is a test-only optional tool,
not a workspace runtime dependency.

## M1-B06 — Native desktop host and privacy controls

The independently packaged desktop host is `desktop/`, with a pinned
Electron runtime and no npm runtime dependency graph. It reuses the exact
embedded Go workspace via a fresh numeric loopback bridge. This is an
Electron desktop window, not a platform-widget rewrite. The additional
runtime has a larger footprint than a system WebView; keeping this
component out of the root Go module preserves the small gateway binaries.

### Start and lifecycle

The default application opens a window, starts only the workspace bridge,
and attaches to an existing gateway at http://127.0.0.1:8787. Enter a
client key as before. In Settings, Start configured gateway selects a
user-provided JSON config; the desktop does not generate or overwrite
that config or its keys. Go validates the decoded configured listen
address against the chosen exact numeric loopback endpoint, before
opening gateway state. The listener must bind before a private readiness
message is emitted. Occupied ports are refused; never terminate an
external gateway. The owned child receives EOF on stdin when the desktop
closes (including abnormal parent termination); if it fails to exit,
the desktop terminates only its own child. Both additions are opt-in;
ordinary `archway serve` and `archway-desktop` behavior remains compatible.

For a different endpoint or explicitly managed configuration, use
desktop executable arguments:

```sh
archway-ai --archway-gateway-url=http://127.0.0.1:8787 --archway-gateway-config=/path/to/config.json
```

On Windows use the packaged Archway AI.exe, on macOS the app bundle
executable. For development with the verified Electron distribution,
build archway and archway-desktop into the same directory and run
Electron with the desktop/ app directory and `--archway-bin-dir=/path/to/bin`.
No shell interpolation, arbitrary renderer paths or remote browser
navigation is permitted. The native application uses single-instance
locking and normally leaves Chromium sandboxing enabled.

### Security and privacy boundary

- Context isolation, sandboxed renderer/preload, Node integration disabled.
  Narrow, sender-frame-checked IPC methods support only native status,
  user-approved credential actions and gateway start/stop.
- Ephemeral renderer session; no remote navigation, popups, embedded
  webviews, or external renderer network requests. Only the exact bridge
  origin, known application paths and same-origin blob exports are allowed.
- The client-key vault is opt-in. Electron safeStorage encrypts a small
  endpoint-bound file using the platform's OS-protected key provider
  (Keychain on macOS, DPAPI on Windows, supported secret-store backends
  on Linux). Do not confuse this with storing provider API keys in the
  OS keychain; the gateway vault remains authoritative for provider keys.
  Linux basic_text or unknown/unavailable backends are rejected. No
  automatic key transmission: retrieving a saved client key requires
  confirmation. Same-user malware and replaced loopback listeners remain
  outside this trust boundary; use only trusted processes. This pinned
  Electron 45 implementation uses the synchronous backend-specific
  safeStorage API because its Linux plaintext-backend check is explicit;
  audit the replacement asynchronous API and fail-closed semantics before
  upgrading Electron 46+.
- Native mode enables the existing encrypted-history capability in the
  private application data directory, but a passphrase is still required
  to persist/unlock chats. Session-only remains the default.
- The session-only Require verified local-only gateway policy checkbox asks
  the gateway to enforce local-only chat. A capability probe must explicitly
  advertise support AND gateway/client local-only policy; the actual
  authenticated inference request is checked again by the gateway.
  Older gateways fail closed when this option is enabled. The badge means
  the gateway enforces local-only egress, NOT proof of upstream model
  execution, upstream runtime telemetry or OS-wide offline operation.
  Provider catalog management is independently governed by gateway policy.

## M1-B07 — Cross-platform packaging preview

`desktop/runtime-lock.json` records official Electron release SHA-256
values for six OS/architecture pairs. Build on the matching OS using
the separately reviewed Go toolchain. No npm install or third-party
installer framework is necessary. The existing Go release workflow and
archive names are unchanged.

```sh
python scripts/package-desktop.py
python scripts/verify-desktop.py dist/desktop
```

Outputs are stored separately in dist/desktop:

| Platform | Preview distribution |
|---|---|
| Windows x64/arm64 | Portable ZIP plus explicit per-user PowerShell install/uninstall scripts and Start-menu shortcut |
| Linux x64/arm64 | Portable tar.gz plus Debian .deb and desktop entry |
| macOS x64/arm64 | App bundle ZIP, DMG, ad-hoc signing verification |

The platform matrix packages one native architecture per hosted runner;
additional architecture entries support manual builds on matching OS.
Linux requires an OS with a functioning Chromium sandbox (e.g. user
namespaces); do not turn off sandboxing for regular use. Install the
Debian package with the platform package manager when distribution is
approved. Windows preview is not yet MSI/MSIX or signed EXE setup.
macOS ad-hoc signing is not Developer ID signing, notarization or
Gatekeeper clearance. The packaged app uses its own preview version
0.1.0; this is not a tagged gateway or desktop release.

The inventory contains the runtime source/hash, source revision/dirty
flag, Go binary digests and reviewed notices. Verification reopens
portable archives, checks embedded binary hashes, notices and package
checksums, and checks native installer/container structure. Electron's
MIT and bundled Chromium third-party notices are preserved. This is a
component-level inventory, not a full Chromium SBOM, dependency code
audit or vulnerability clearance. Review the official runtime updates
and security advisories, OS dependency licenses, signing identity,
notarization and production provenance before release. CI generates
short-lived unsigned preview artifacts only; no tags, publishing, signing
certificates or paid services are configured.

### Current evidence and limitations

Local Linux builds produced a checksum-verified portable archive and .deb.
The Electron UI was exercised against an actual compiled owned gateway
and mock streaming provider: an isolated preload, no renderer require,
local-only chat/indicator, unavailable credential backend refusal, and
owned-child shutdown. The restricted headless test environment lacked
Unix domain sockets, a real desktop keychain and OS sandbox support; a
temporary test-only copy omitted single-instance locking and was launched
with a headless/no-sandbox test flag. Those bypasses are not in production
source or packaging. Screenshots are real Electron renderer captures with
mock model data, without OS window decorations. Windows/macOS packaging
and genuine secure storage/sandbox behavior on installed systems require
hosted/platform validation. Do not mark M1 production release complete
until those checks and signing/release gates pass.
