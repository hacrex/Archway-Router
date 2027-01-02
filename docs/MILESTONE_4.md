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
