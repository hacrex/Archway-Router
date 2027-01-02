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

## B03/B04 — Multi-model collaboration and contextual intelligence

The new operator-only `archway intelligence collaborate` command compares
two to four explicitly selected distinct logical routes. Optionally add
one independent reviewer and one synthesizer route. The related
`archway intelligence contextual` command takes a single reviewed route
and explicit memory and/or document context. Both reuse the B01/B02
protected capability planner and text response validator. No new HTTP
endpoint, model downloads, dependency, or desktop redesign.

### Collaboration stages

1. Preflight every requested answer, reviewer and synthesis route before
   sending any task content. Require declared support for chat (and
   reasoning for the reasoning task class), protected policies and
   advertised context/output limits. If any role is denied, unknown or
   incompatible, fail before generation. All role route names must be
   distinct; aliases, fallback targets or underlying providers may be
   shared, so route-name distinction does not prove independent models.
2. Produce two to four sequential independent answers to the same task
   and selected context. No contributor receives another answer.
3. If explicitly selected, the reviewer compares the candidate answers,
   identifies omissions, errors and disagreement and returns a critique.
4. If explicitly selected, the synthesizer receives the candidates and
   any critique to propose a combined answer. Neither critique nor
   consensus is proof of factual correctness.

All stages are one-shot non-streaming chat completions with no tool
definitions, no tool execution, no automatic retry and no substitution
of a different route. An incomplete response or unrequested tool call
fails validation. Route eligibility is rechecked before and after each
human approval. The gateway's own target selection, trimming and budgets
remain authoritative. No atomic configuration snapshot is guaranteed;
existing protected/local-only request headers remain enforced.

### Usage

Set ARCHWAY_INTELLIGENCE_GATEWAY_KEY to a scoped key for the exact routes.

```sh
archway intelligence collaborate -participants local-a,local-b \
  -reviewer local-review -synthesizer local-synthesis \
  -task code -task-file ./question.txt -gateway http://127.0.0.1:8787 \
  -audit /absolute/private/audit -context-bytes 16384
```

Omit reviewer and synthesizer for comparison only. Reviewer and synthesis
are individually optional. Supported task classes are chat, code and
reasoning. A route deliberately selected for this operation does not
need a discovery/model download. Choose known capable routes and respect
platform-specific context limits.

### Explicit contextual intelligence

Optionally specify the existing encrypted agent workspace with
`-memory-store ./private-agents -memory-profile PROFILE` and/or the encrypted
knowledge store with `-store ./knowledge -limit 3`. The respective existing
ARCHWAY_AGENT_WORKSPACE_KEY and ARCHWAY_KNOWLEDGE_KEY must be present.
Only operator-authored notes from the named profile are selected; its
system instructions, model configuration, tool list and job history are
not sent. The selected profile's local-only privacy restriction applies
to the entire operation, including derivative model outputs; the notes
are never sent to cloud-authorized routes, even with a cloud consent flag.
Review is required for every outgoing payload.

Knowledge retrieval uses the existing offline authenticated lexical search,
selecting at most four whole chunks; no embedding server, remote search,
parser or external source is used. Missing evidence fails before generation
rather than silently omitting requested document context. The request
uses numbered excerpts only, not file paths, document or chunk IDs,
filenames or local range metadata. Local result includes a source-number
mapping to document/chunk ID, filename and exact original byte/line ranges.
The model is instructed to distinguish evidence from inference. These are
source references, **not** verified answer citations or semantic entailment;
use the existing `intelligence run -task document` grounded RAG handler
for exact quote validation. Contextual outputs do not automatically become
durable memory.

For a single model with reviewed knowledge or memory:

```sh
archway intelligence contextual -route local-general \
  -task-file ./question.txt -gateway http://127.0.0.1:8787 \
  -memory-store ./private-agents -memory-profile ops-assistant \
  -store ./knowledge -limit 2 -audit /absolute/private/audit
```

This is a stateless contextual turn; the operator explicitly selects context
again on later turns. It does not create a saved conversation or automatically
mine model responses for future memory. Stores are held under their existing
locks for the operation, keeping selected context and profile policy stable.

### Disclosure and budgets

Every exact outgoing JSON payload is displayed as untrusted escaped data
to the interactive operator, with logical route, stage and execution class.
A fresh typed challenge is required to send it, including to local models.
Cancellation or rejection stops all later stages. This is operator
confirmation, not independent human authentication. No unattended approval
flag or cross-model output sharing without review.

- `-allow-cloud-generation` is required for cloud-authorized routes.
- `-allow-cloud-context` is separately required if memory/document context
  will reach any cloud-authorized route (including reviewers/synthesizers).
- `-allow-cloud-collaboration` is separately required for any cloud-authorized
  critique/synthesis that would receive another model's output.
- All requested stages' privacy requirements are checked before any generation.
  An all-local snapshot under a hybrid policy is cloud-authorized, not
  proven offline; only enforced local-only policy qualifies for the local
  disclosure branch. No cloud fallback on failure.

Limits: 2–4 independent answers + optional review + synthesis, maximum six
logical requests (single contextual turn: one). Explicit max-requests,
per-request 1–32 KiB, cumulative 256 KiB, per-request 64–2048 requested
output tokens, total requested allowance up to 12,288, overall timeout
1s–10m, task file 8 KiB, response text 8 KiB. Context has up to eight
512-byte memory notes, four whole excerpts (each up to 4,800 bytes) and
16 KiB combined raw context. Serialized payloads count against request
byte limits; if review/synthesis exceeds limits, stop rather than silently
truncate evidence or outputs. The full planned requested token allowance
must fit before generation. Requested allowances and logical model requests
are not actual usage or hard billing guarantees; underlying gateway
routing can make multiple target attempts.

Metadata-only private JSONL audit records approval proposals, synced
request intent, response receipt and terminal state with stage/route,
execution class and counters; no prompts, memory, excerpts, model answers,
source metadata or credentials. Output JSON includes prior successful
answers and local source references even if a later stage stops, with
explicit completed, denied, budget_exhausted or failed state. No automatic
persistence of answer content, encrypted resumable collaboration state,
tool calls, or automatic model execution on resume. Handle stdout as
sensitive data. Existing gateway body logging is disabled for these
protected requests. Audit metadata is not tamper-proof.

### Validation and remaining work

Tests use loopback simulated models, encrypted local context, and the
actual Go gateway against a simulated provider. They cover independent
answers, review/synthesis transfer, single contextual selection, unchanged
exact reviewed payload, metadata-only audit, local source mapping, no
matching evidence, separate cloud consents, local-profile restriction,
unauthorized reviewer, duplicate routes, token/request/byte budgets,
denied approval, cancellation, route drift and invalid model responses.
No live inference/provider comparison or third-party MCP calls.

Remaining: actual model/provider quality/interoperability, claim-level
grounding and independent verification, persistent contextual chat history,
automated memory extraction (only with consent), parallel collaboration,
multimodal execution and visible desktop integration. Next B05/B06 can add
bounded multimodal and productivity workflows without redesigning UI.

## B05/B06 — Multimodal intelligence and productivity workspace

A protected, one-turn productivity engine is shared by the Go CLI and the
existing desktop/web workspace. Built-in immutable templates cover
summarization, action-item extraction, research-evidence review, drafting and
image analysis. Templates do not browse, run tools, modify files, access RAG
stores or schedule background actions; use the existing contextual/RAG and
agent workflows for those separate capabilities.

```sh
archway intelligence productivity list
archway intelligence productivity run -template action-items \
  -task-file ./meeting-notes.txt -candidates local-general \
  -gateway http://127.0.0.1:8787
archway intelligence productivity run -template image-analysis \
  -task-file ./question.txt -image ./diagram.png -candidates local-vision \
  -gateway http://127.0.0.1:8787
```

Use `ARCHWAY_INTELLIGENCE_GATEWAY_KEY` with a scoped client key. The CLI requires
an interactive terminal and an explicit review of the template, system
instructions, prompt, selected route, policy, and sanitized image metadata
before generation. Existing `intelligence plan -task vision` remains a
metadata-only plan with its original handler value; `intelligence run` does
not accept implicit media. The new command is the explicit image path.

The workspace adds one Productivity navigation button and a dialog using
existing UI controls. It uses the currently selected model route, retrieves
the same template catalog, and presents a preview before sending. The
loopback bridge validates the request, sanitizes the image and resolves the
route without generation; an explicit user confirmation sends the same
inputs and the preview digest. The server recomputes the digest from the
review, rejects a changed review, and rechecks route capabilities before
sending. This digest binds the displayed review, not an authentication
credential or single-use server token. Existing host/origin/client-key
requirements remain; the normal chat API is unchanged. Closing the dialog
cancels the client request and clears the session-only controls/result.
The image, prompt and result are not automatically saved to conversation
history; cancellation does not guarantee reversal of upstream inference.

### Media, privacy and bounds

- Exactly one explicitly selected local JPEG/PNG, at most 512 KiB input
  and sanitized output, up to 2048 pixels on each side. Decode before sending,
  re-encode pixels to remove metadata and appended content, transmit only an
  inline data URL. No network URLs, SVG, animated formats, audio, video,
  standalone OCR or PDF processing. Re-encoding may change JPEG quality and
  discard image orientation/metadata; sensitive information visible in the
  pixels is not redacted.
- Route requires positively declared adapter and effective chat/vision
  support across authorized targets. No model/provider fallback outside the
  selected logical route; gateway policies and existing target routing remain.
- Enforced local-only by default. Cloud generation needs
  `-allow-cloud-generation`, and any image sent over a cloud-authorized
  route additionally needs `-allow-cloud-image` (equivalent separate desktop
  choices). Hybrid policy is not proof of offline execution.
- Nonempty UTF-8 prompt up to 8 KiB; serialized text must also fit the
  existing context-byte budget, excluding the separately bounded media
  payload. Full gateway capability and conservative trim/budget checks still
  apply, including any rejection due to base64 size. No claim of exact visual
  token budgeting. Workspace uses 8 KiB text and 512 requested output tokens.
- Responses must be complete, single assistant text answers with no tool calls.
  No automatic persistence, external uploads, or browser-side remote image
  loading. All data passing to a selected inference provider remains subject
  to that provider/runtime's retention behavior.

Tests cover sanitized media, unsupported formats/dimensions, symlink rejection
where supported, template execution, no generation on denied review, route
drift, unknown capabilities, separate cloud consent, actual Go gateway
multimodal transport to a simulated local provider, workspace origin/key
guards, preview-only metadata and changed-review rejection. Live model
vision quality and cross-provider interoperability remain unverified.

### Hosted browser acceptance gate

The Linux CI job `Workspace browser smoke (Chromium)` installs a pinned,
test-only Playwright version and its managed Chromium, compiles both existing
Go binaries, and runs the browser suite against a loopback synthetic provider.
It exercises approved/denied productivity previews and inline PNG analysis,
verifies provider call counts and chat export isolation, then runs the
existing encrypted history, streaming, model management and BYOK checks.
Screenshots of synthetic chat, productivity results and image review are
retained as a CI artifact. No real provider or client secrets are used,
and no application runtime dependency is introduced. The gate is not passed
until the hosted run succeeds; actual native desktop and live-model
validation remain separate.
