# M4 — MCP & Tool Intelligence

## B01/B02: opt-in local MCP client and operator tool execution

M4 builds on M3's encrypted knowledge workspace. It adds an independent Go
standard-library CLI/package, with no changes to HTTP routes, gateway auth,
desktop artwork or existing UI. No imported MCP SDK or server binaries.

The preview implements one-shot MCP stdio sessions using the 2025-03-26
protocol revision: JSON-RPC 2.0 initialization, initialized notification,
paginated tools/list and tools/call. The server must advertise tools and
negotiate the pinned revision. No HTTP/SSE, OAuth, subscriptions, roots,
sampling, elicitation, resources or prompts. Server-initiated requests fail
closed. Untrusted tool descriptions, schemas and results are not sent to a
model. Only the explicitly named, allowlisted tool that is advertised by
the live session can be invoked. JSON object arguments are checked for
size and syntax, not full JSON Schema semantics.

### Registry and approvals

Create a private directory, review a trusted standalone MCP server and
calculate its SHA-256 using the platform's checksum utility. Create
an operator-owned registry file, for example:

```json
{
  "servers": [
    {
      "id": "my-trusted-server",
      "executable": "/absolute/path/to/reviewed-server",
      "sha256": "REPLACE_WITH_64_LOWERCASE_HEX_DIGITS",
      "args": [],
      "enabled": false,
      "allowed_tools": ["example_tool"],
      "timeout_seconds": 30
    }
  ]
}
```

Set enabled to true only after review. Use an absolute executable path
and explicit argument array; Windows paths need JSON escaping.
The executable is checked against the declared SHA-256 before every
launch. No automatic downloads, package managers, shell interpolation,
PATH lookup, inherited API keys or automatic server startup. A registered
binary can itself execute other programs, so never register unknown code.

```sh
archway mcp list -registry ./mcp.json
archway mcp plan -registry ./mcp.json -server my-trusted-server -operation discover
archway mcp discover -registry ./mcp.json -server my-trusted-server -approve REVIEWED_DIGEST -audit /absolute/private/audit
archway mcp plan -registry ./mcp.json -server my-trusted-server -operation call -tool example_tool -arguments ./arguments.json
archway mcp call -registry ./mcp.json -server my-trusted-server -tool example_tool -arguments ./arguments.json -approve REVIEWED_DIGEST -audit /absolute/private/audit
```

Review the exact manifest and argument file before supplying the digest
output by plan; plan and list never launch a process. The digest binds the
server registration, operation, selected tool and normalized arguments.
It is deterministic and replayable, not an authentication credential or
independent human-presence proof. Each invocation requires an explicit
matching flag. No daemon/model/web route accepts these permissions.
An approval covers startup, discovery and (for call) one invocation.
A server may have side effects even during initialization or discovery.
There is no automatic retry on error, including timeouts.

### Process and audit boundaries

Each approved operation launches a separate process with a temporary
working directory, minimal environment (temporary HOME/USERPROFILE/TMP
paths and Windows SystemRoot where needed), no archway credentials
inherited, bounded output and a 1–120 second timeout. Stderr is discarded.
Only the direct process is terminated; descendants may outlive it. This
is NOT a sandbox: the executable runs with the user's OS permissions,
may access files, network, subprocesses and secrets available through
other channels. Pinning the binary does not pin its dependencies or
prevent a race if an attacker can modify its path. Protect the registry,
executable, parent directories and audit directory; use an external
sandbox/container/VM for untrusted tools. No claim of offline enforcement.
Do not pass secrets in registry arguments, because process arguments
can be observable.

Boundaries: 32 registrations, 32 server arguments, 128 allowlisted tools,
64 KiB registry/argument file, 256 KiB per JSON-RPC message, 128 incoming
messages and up to eight tool-list pages/128 tools. Unsupported or malformed
responses abort; tool error results are distinguished from success.

Create the absolute audit directory yourself with restrictive OS
permissions (0700 Unix; restricted ACL Windows). Each approved session
gets a unique JSONL audit file. Intent is fsynced before launch; completion
records completed, tool_error or failed. An interrupted run may contain
only intent. Metadata contains timestamp, server ID, operation, tool and
state, but not arguments, payloads, digests, environment or output.
This is local operational evidence, not tamper-proof logging or proof
that a failed call did not execute. Tool output is printed as untrusted
JSON; handle terminal history and result files accordingly.

### Validation and remaining gates

Synthetic subprocess tests verify protocol exchange, paginated discovery,
tool execution, denied/tampered approvals, missing allowlisted tools,
binary hash mismatch, timeout, malformed responses, oversized responses,
duplicate tool names, server requests, environment reduction and metadata-only
audit. No third-party MCP process was started.

Follow-on: actual Windows/macOS hosted CI, approved third-party server
interoperability, stronger OS sandbox/process-tree lifecycle, authenticated
single-use approval store, full JSON Schema validation, network transports,
desktop controls, model-neutral tool orchestration, agent loops and policy.
No autonomous agent or automatic model tool execution in B01/B02.

Protocol reference: https://modelcontextprotocol.io/specification/2025-03-26

## B03/B04 — Universal tool calling and bounded agent orchestration

The new opt-in `archway agent run` CLI composes the protected existing
chat gateway with the B01/B02 operator-reviewed MCP registry. It is a
single-session, interactive agent preview, not a daemon or background
autonomous worker, and does not change desktop UI, branding or ordinary
gateway API contracts.

### Model modes

- `native` (default): uses non-streaming OpenAI-compatible chat tool
  definitions, exactly one complete function call per turn, and correlates
  a subsequent tool message by call ID. All authorized route targets must
  advertise effective tool support; legacy function_call, parallel calls,
  incomplete responses and repeated call IDs fail closed.
- `json`: explicitly choose this mode for chat models without native tool
  calling. The assistant must return a single strict JSON decision
  (call with object arguments, or final answer); the host validates it and
  wraps reviewed tool results as untrusted data. No automatic fallback.
- Catalogs are constructed from enabled server allowlists (maximum 24
  entries, generated aliases tool_1 etc.); executable paths, hashes,
  launch arguments and credentials are not sent to the model. Generic
  object schemas and server/tool names are used, not dynamically imported
  descriptions or full JSON Schema validation. Discover and review tools
  independently with B01/B02 before registering them. The live MCP session
  must advertise the exact allowlisted name before invocation.
- Gateway preflight checks authorized route capabilities on each turn.
  Request-time protected and local-only headers reuse the M3 policy guard
  and suppress gateway body logging. Context byte ceilings conservatively
  check advertised token limits, not exact tokenization. Cloud use is
  explicitly opt-in; no automatic local-to-cloud fallback.

### Run a task

Create a local UTF-8 task file (max 8 KiB), review the registry and configure
a scoped gateway client key in ARCHWAY_AGENT_GATEWAY_KEY. An actual local
numeric loopback gateway with protected local-only policy is required by
default. Use a private, existing absolute audit directory.

```sh
archway agent run -registry ./mcp.json -task-file ./task.txt \
  -gateway http://127.0.0.1:8787 -chat-model ROUTE \
  -audit /absolute/private/audit -mode native \
  -max-turns 5 -max-calls 3 -answer-tokens 512
```

Use `-mode json` for explicit JSON-mode orchestration. For a cloud-capable
route, provide `-allow-cloud-generation` to send task/model context and
`-allow-cloud-tool-output` to permit approved tool result disclosure.
Without the second flag, a cloud-enabled run stops before executing a
proposed tool. Cloud calls may cost money; existing gateway strict budgets
and routing policy remain authoritative.

The CLI requires character-device stdin and a new random typed challenge
for each proposed tool execution and for each exact result before it is
shared with any model (even local). Review the complete normalized object,
server/tool and registry first, and then the output separately. Enter
anything else to stop. The challenge is not a cryptographic proof of a
human's presence or authentication; trusted interactive host only.
There is no API, unattended yes flag, agent access to stdin, or persistent
permission grant. Tool output is untrusted and may contain sensitive data
or prompt injection. Approval of a call does not approve its result.
The direct MCP subprocess may still access its own network/files; existing
B01/B02 sandbox limitations remain. Do not register untrusted binaries.

### Budgets and history

- Maximum 1–12 model turns, 0–8 tool attempts, 64–2048 requested completion
  tokens per turn, 1–32 KiB per request and up to 256 KiB cumulative
  serialized request bytes. Arguments and result payloads max 8 KiB each.
  Model-response bodies bounded at 128 KiB; answer content at 16 KiB.
- Total timeout 1 second–10 minutes; no new tool on the final turn or after
  the tool-attempt limit. One tool per turn; no automatic retry of tools
  or model requests by the agent. Underlying gateway routing may make
  multiple upstream attempts; these bounds are host logical requests,
  not actual billed token or dollar guarantees.
- A fresh private JSONL history records timestamps, states, turn, registered
  server/tool and associated MCP audit ID. Intent is synced before model
  requests and approvals before tool launch. No task, model response,
  arguments, result, digest or key is written to history. This is metadata
  only, not encrypted conversation memory or tamper-proof audit.
- Run returns a state such as completed, denied, result_not_shared,
  tool_or_turn_budget, byte_budget, cloud_tool_output_not_consented or
  failed. A budget stop is not a completed task. Failed/time-limited calls
  may have had side effects; never retry automatically. A crash can leave
  partial history. The model answer is untrusted, not evidence of success.

Validation: native and JSON mock model loops exercise approval and
disclosure separation, unknown tools, duplicate/multiple call rejection,
cloud restrictions, last-turn/call limits, invalid outputs and audit
privacy; a loopback HTTP simulation integrates with a real test MCP
subprocess. Gateway preflight tests cover legacy policy, cloud denial,
capability denial, context limits, redirects and legacy function calls.
No live cloud inference or third-party servers were used.

Still required: real-model/adapter interoperability and quality testing,
full schema mapping, adversarial evaluations, OS sandbox/network controls,
persistent resumable state, richer explicit policy/approval UX, parallel
tool execution and visible desktop integration. B03/B04 deliberately
remain conservative and human-mediated rather than autonomous.
