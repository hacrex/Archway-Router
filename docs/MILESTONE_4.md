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

## B05/B06 — Encrypted agent workspace, profiles and checkpointed workflows

The opt-in `archway agent workspace` CLI adds encrypted local storage for
agent-specific instructions, model route, execution policy, tool subset,
budgets, operator-authored memory, reusable workflow definitions, job stage
state, outputs and metadata. Existing `archway agent run` stays available;
no desktop design, branding or normal gateway API changes.

### Initialize and define an agent

```sh
archway agent workspace keygen
# Set ARCHWAY_AGENT_WORKSPACE_KEY to the generated value in a secure way.
archway agent workspace init -store ./private-agents
```

Use a separate 32-byte key (64 hex digits), not a model or gateway API key
or the knowledge-store key. Keep a secure backup; losing it makes data
unreadable. The store uses AES-256-GCM, random nonces and authenticated
format-associated data, a private directory, stable exclusive lock, bounded
regular-file reads and synced encrypted temporary-file replacement. It opens
only its own versioned record and refuses to initialize unrelated nonempty
directories. Unix directory permissions are checked; on Windows the
operator must restrict ACLs. Windows directory fsync is not portable.
This is trusted local storage, not protection against someone controlling
the running OS, access to the key, deletion or restoring an older valid
encrypted snapshot. Deleting records rewrites the current file, not
guaranteed secure erasure of old disk blocks/backups. Existing metadata-only
agent/MCP audit files remain separate and unencrypted.

Example reviewed profile JSON (`profile.json`; adapt the model route and
tool server/name to the actual local registry):

```json
{
  "name": "ops-assistant",
  "instructions": "Explain the observed evidence, and ask before performing changes.",
  "gateway": "http://127.0.0.1:8787",
  "model": "local-route",
  "execution": "local",
  "mode": "native",
  "tools": [{"server": "my-trusted-server", "tool": "example_tool"}],
  "memory": [],
  "max_turns": 5,
  "max_calls": 3,
  "answer_tokens": 512,
  "context_bytes": 16384,
  "total_bytes": 65536,
  "timeout_seconds": 300
}
```

```sh
archway agent workspace profile-put -store ./private-agents -file ./profile.json
archway agent workspace memory-add -store ./private-agents -name ops-assistant -file ./note.txt
archway agent workspace profile-show -store ./private-agents -name ops-assistant
```

Memory is deliberate operator-written notes (up to eight, 512 UTF-8 bytes
each), not autonomous ingestion, vector memory or model-generated durable
facts. Notes and instructions are treated as untrusted/profile context;
they cannot widen execution permissions. `memory-clear -confirm` removes
the notes from the current workspace. A profile update or memory change
invalidates previously pinned jobs; create a fresh reviewed job. Profiles
require one or more existing allowlisted tools, maximum 24; no tool
installation or executable launch occurs when saving profiles.

### Reusable workflows and resumable jobs

Example `workflow.json`:

```json
{
  "name": "diagnose",
  "steps": [
    "Review the configured environment and collect evidence.",
    "Summarize the prior observation and suggest a remediation plan."
  ]
}
```

```sh
archway agent workspace workflow-put -store ./private-agents -file ./workflow.json
archway agent workspace job-create -store ./private-agents -id case-1 \
  -profile ops-assistant -workflow diagnose -registry ./mcp.json
archway agent workspace job-run -store ./private-agents -id case-1 \
  -registry ./mcp.json -audit /absolute/private/audit
archway agent workspace job-show -store ./private-agents -id case-1
# Run the same job-run command to execute the next pending stage.
archway agent workspace list -store ./private-agents
```

Use ARCHWAY_AGENT_GATEWAY_KEY for actual generation. The job snapshots the
workflow stage text and binds the entire reviewed profile and selected MCP
registry to digests. At each invocation it intersects profile tool refs
with currently enabled live registry servers/allowlists, rechecks the
selected executable registration, and refuses changed/revoked profiles or
selected configurations. Unselected tools cannot leak into the agent
catalog. Workflow edits affect new jobs only. Live executable hash and tool
advertisement checks remain enforced by B01/B02 at each call.

Each `job-run` executes **one pending stage**, requiring a fresh interactive
review of the selected profile instructions, route, tool refs, exact task
context, memory and previous stage output before contacting the model.
Previous stage output is included as explicitly untrusted JSON data,
capped at 2 KiB plus a truncation marker; full returned answers are saved
encrypted, up to 16 KiB. The combined serialized task is limited to 8 KiB;
over-budget prompts are rejected rather than silently dropping notes.
The original B03/B04 typed confirmation is still required for each tool
call and independently for each disclosure. A cloud profile requires
`-allow-cloud-generation` every run, and `-allow-cloud-tool-output` before
cloud tool execution/disclosure or forwarding a previous stage's answer.
A local profile rejects cloud flags. The gateway retains request-time
local-only/protected checks. No automatic cloud fallback.

Stage lifecycle: pending -> running (synced intent before model contact)
-> completed (model answer recorded) or blocked (failure, denied tool,
budget stop, uncertain result). The next invocation resumes only at the
next pending stage, never replays a running or blocked stage. A process
interruption leaves running state on disk. After independently checking
what occurred, the operator may explicitly record a verified outcome
from a local file and advance without re-execution:

```sh
archway agent workspace job-resolve -store ./private-agents -id case-1 \
  -file ./verified-outcome.txt -confirm
```

An operator resolution is recorded distinctly as operator_resolved;
neither resolution nor a model answer proves a remote effect. Do not
invent success or retry uncertain side effects. Profile drift prevents
further execution; deletion or explicit new jobs require operator review.
The lock is held for the entire stage execution, serializing workspace
commands. A failed checkpoint write requires closing/reopening and
inspecting the stored state; never automatically retry an uncertain action.

`profile-show`, `workflow-show` and `job-show` intentionally decrypt to stdout.
`list` and `job-run` print only name/status summaries. To remove current data,
use `delete -kind profile|workflow|job -name NAME -confirm`. Deleting a
profile prevents its jobs from running; job snapshots retain workflow
text independently of workflow deletion. Bounds: 16 profiles, 16 workflow
templates, 32 jobs, 1–6 stages each, 2 MiB total encrypted record; each
stage retains its own B03/B04 logical turn/tool/token/byte/time limits.
Budgets are per stage, not a hard aggregate cost cap.

### Validation and remaining gates

Local tests cover wrong keys and ciphertext tampering, encrypted persistence,
profile tool intersection, durable running intent, close/reopen/resume,
completed and interrupted stage replay refusal, manual reconciliation,
profile/registry drift, revoked tools, memory clearing, cloud consent,
denied stage review and uncertain failures. A simulated protected loopback
gateway exercises the actual agent engine across two stages. Existing MCP
subprocess and gateway regressions remain in the suite.

This is a CLI/backend workspace preview, not visible desktop controls,
intra-turn checkpoint/resume, autonomous memory extraction, parallel
workflow scheduler, tamper-proof/rollback-resistant store or OS sandbox.
Real model/service interoperability, hosted platform validation, stronger
crash/power-loss durability and adversarial evaluations remain release gates.
