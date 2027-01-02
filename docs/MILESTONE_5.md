# M5 — Unified Intelligence & Productivity

## B01/B02 — Task-aware routing and unified execution foundation

Archway's existing gateway, encrypted knowledge store, MCP agent engine and
agent workspace are retained. This batch adds an opt-in Go CLI/package,
`archway intelligence`, using existing scoped gateway APIs; no new HTTP
endpoint, network-facing permission, desktop redesign or dependencies.

### Explicit task routing

The task class is selected by the operator, not inferred from prompt
keywords or by a remote classifier. Up to 12 ordered candidate logical
routes are supplied by the operator. Planning makes only authorized,
bounded GETs to the existing gateway capability endpoint. No task text,
documents, tools, registry, profile, secrets other than the scoped
gateway authentication key, or model inference are sent during planning.
No provider discovery or model download is performed.

| Task class | Required advertised effective capabilities | Handler |
|---|---|---|
| chat | chat | Protected one-turn text answer |
| code | chat | Protected code guidance (no code execution) |
| reasoning | chat, reasoning | Protected text answer on reasoning-capable route |
| structured | chat, structured_output | JSON object completion, validated JSON |
| document | chat | Encrypted knowledge store, offline lexical RAG |
| agent | chat, tools | MCP human-approved native function loop |
| agent-json | chat | Explicit JSON-decision agent loop |
| vision | chat, vision | Plan only; no media execution in B01/B02 |

All authorized targets for a route must declare each required effective
and adapter capability as supported. Unknown, unsupported or malformed
metadata cannot qualify. A configured model name or feature declaration
does not prove real inference quality. Code routes do not have a benchmark
ranking; operator order selects among eligible candidates. Reasoning
classification selects a capable route but does not request a specific
reasoning effort; target configuration remains authoritative. The planner
requires a declared chat adapter capability, conservatively excluding
routes whose metadata only advertises another protocol, even if the
gateway may translate it.

Ranking order:

1. Enforced local-only gateway or client policy, numeric loopback local
   targets, advertised request-time local/protected guards.
2. If cloud generation is explicitly consented, protected routes with
   an all-local target snapshot (still cloud-authorized, not an offline guarantee).
3. Other protected classified routes, only with cloud consent.

Operator-supplied order resolves equal ranks. Metadata failure, denied
route access, no authorized targets, incompatible targets, unknown
capabilities and context/output ceilings produce per-candidate reason
codes. A protected policy is mandatory even when cloud use is opted in.
A hybrid gateway's all-local target snapshot alone is NOT enforced
local-only policy; without explicit cloud consent it is rejected.
Every local target must be classified and loopback; upstream runtime
network activity outside Archway is not proven.

The selected route is rechecked before execution. A change in eligibility,
privacy classification or target class fails the request; no automatic
reselection after execution begins. Capability data is a configuration
snapshot, not an atomic lock over configuration changes. Existing
request-time gateway policy, authentication, trimming and budget guards
remain authoritative. The gateway may still fail over among targets inside
the chosen route; the intelligence layer does not retry another route.
No cost/latency optimization, model benchmark or live health scoring is
implemented in this batch.

### Usage

Set ARCHWAY_INTELLIGENCE_GATEWAY_KEY to an existing scoped gateway key
authorized only for the desired routes. Gateway must be an explicit
numeric HTTP loopback origin including port. A local-only protected key
or gateway is the default supported privacy mode.

```sh
archway intelligence plan -task code -candidates local-code,local-general \
  -gateway http://127.0.0.1:8787 -context-bytes 4096

archway intelligence run -task chat -candidates local-general \
  -gateway http://127.0.0.1:8787 -task-file ./question.txt -context-bytes 4096

archway intelligence run -task document -candidates local-general \
  -gateway http://127.0.0.1:8787 -task-file ./question.txt \
  -store ./knowledge -limit 5 -context-bytes 4096

archway intelligence run -task agent -candidates local-tools,local-general \
  -gateway http://127.0.0.1:8787 -task-file ./task.txt \
  -registry ./mcp.json -audit /absolute/private/audit -context-bytes 4096
```

The document task uses the existing ARCHWAY_KNOWLEDGE_KEY, authenticated
decrypted local lexical retrieval and M3 grounded generator; no embedding
network calls. It retains exact quote/range verification, bounded excerpt
selection and abstention. This unified handler is lexical-only: existing
semantic/hybrid indexing and search remain available through knowledge
commands. The agent handlers use existing M4 tool allowlists, scoped
gateway protection, subprocess validation, metadata audit, budgets and
fresh interactive approval for exact calls and result disclosure. The
existing encrypted profile/job workspace remains available separately; this
batch does not silently create a persistent agent job. Noninteractive agent
calls are rejected. Provide explicit `-allow-cloud-generation` to consider
cloud-authorized routes, and additionally `-allow-cloud-tool-output` to
permit reviewed cloud agent tool results. A local-only selected route does
not accept cloud-output flags. No automatic model-to-tool execution without
the existing review gates.

The text handler sends no tool definitions, and rejects tool calls,
incomplete/empty responses and oversized output. Structured mode requests
a JSON object and validates a complete object, not arbitrary model output
or a user-specified JSON Schema. Model answers are untrusted content, not
verification of external facts or tool execution.

Bounds: 12 candidate routes; per metadata query 5 seconds; overall planning
30 seconds; 128 KiB response limit; 8 KiB UTF-8 task file; 1–32 KiB context
bytes and 64–2048 requested output tokens. Declared positive model input,
output and context limits are respected with a conservative byte-based
heuristic, not exact tokenization. Zero token limits are unknown, not proof
of capacity. Existing route trimming caps remain authoritative. All API
POSTs use the protected header, and local-only POSTs use the existing
local-only header. The RAG/agent engines repeat their own privacy preflight.
The CLI emits a structured plan and handler result, with no new plaintext
persistent conversation or body logging.

### Validation and next batches

Synthetic gateway tests cover metadata-only planning, policy/local ranking,
all-target capability intersection, unknown and denied routes, context
limits, selected-route drift, no alternate-route retry, protected chat /
JSON response validation, encrypted lexical RAG citations and abstention,
agent dispatch, and vision plan-only refusal. A real Go gateway integration
with a simulated local upstream verifies scoped route authorization, no
provider call during planning, protected execution and trim-cap rejection
without cross-route retry. No live cloud inference or
third-party server was used. Existing gateway and desktop regressions
remain unchanged.

Recommended next batches (subject to review):
- B03/B04: explicit multi-model collaboration and user-reviewed contextual
  memory/knowledge integration. Avoid automatic cloud disclosure.
- B05/B06: bounded multimodal input and productivity workflow integration,
  plus additive desktop controls using the approved existing design.

Real provider interoperability and capability calibration, multimodal
execution, cost/latency ranking, persistent workspace integration through
this dispatcher, and visible desktop integration remain release gates.
