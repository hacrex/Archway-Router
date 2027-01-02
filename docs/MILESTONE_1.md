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
and conversations. Browser/OS extensions, clipboard, process memory,
gateway request logs and configured upstream policies are outside the
workspace's storage promise.

## Acceptance and tests

```sh
go test -race -count=1 ./...
go vet ./...
node --test internal/workspace/web/stream.test.mjs
go build -o archway-desktop ./cmd/archway-desktop
```

- Loopback-only fixed upstream and host; cross-site request guard; rejected
  redirects; strict route/method allowlist; no unrelated forwarded headers.
- Stream incremental chunks with upstream cancellation on disconnect.
- Token and conversation data not persisted by the workspace.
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
| B04 | Persistent conversations, migrations, export/delete, storage encryption decisions | Next |
| B05 | Provider management, capability display, multi-model picker and BYOK through gateway | Planned |
| B06 | Native shell lifecycle, privacy controls, OS keychain and local-only indicators | Planned |
| B07 | Native cross-platform builds/installers and signing/release validation | Planned |

The prototype intentionally does not yet support file attachments, image
inputs, markdown rendering, tools, RAG, MCP or agents. Those require
separate bounded rendering/data and permission controls. Session transcript
history is volatile, not persistent. Native shell and local runtime
management are not implemented by this initial workspace.
