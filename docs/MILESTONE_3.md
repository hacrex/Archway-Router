# M3 — Knowledge Workspace and RAG

## Entry gate

M2 B06 head f30741bec9c41799cefcd2fe7eaa9b73bea02a42 passed all eight
hosted workflow jobs (Go race tests on Linux/Windows/macOS, desktop preview
packages on all three OSes, Docker smoke, and supply-chain validation).
M1 and M2 remain separate unmerged draft PRs. Actual runtime/device tests,
non-Ollama lifecycle operations and signed publisher provenance are still
release gates, not implied by CI. M3 is stacked on M2, not merged to main.

## B01/B02 — Local document ingestion and parsing foundation

This opt-in operator CLI is additive to the existing Go gateway. No UI,
logo, icon, desktop host, inference route, or default configuration changes.
It sends no network requests, runs no models and does not accept filesystem
paths from browser/API clients. No external module dependency is added.

```sh
archway knowledge keygen
# Put the generated ARCHWAY_KNOWLEDGE_KEY value into your private environment.
archway knowledge init -store ./knowledge
archway knowledge ingest -store ./knowledge -file ./notes.md
archway knowledge list -store ./knowledge
archway knowledge chunks -store ./knowledge -id DOCUMENT_ID
archway knowledge delete -store ./knowledge -id DOCUMENT_ID -confirm
```

- Explicit private store directory and separate 32-byte random key, hex
  encoded, distinct from provider credentials. No plaintext key on disk.
  On Unix the store directory must exclude group/other access (0700).
  On Windows use a user-private directory with appropriate ACLs.
- Each document and its metadata (name, format, digest, size, created time)
  are stored together using AES-256-GCM, fresh random nonce, opaque random
  128-bit record ID, and record-name-bound authenticated data. An encrypted
  workspace marker ensures wrong keys cannot initialize or modify the store.
- Store operations hold a stable cross-process lock; encrypted temporary
  files are synced and renamed atomically, with directory sync where
  supported. A crash may leave an encrypted temporary file; no automatic
  recovery/repair or key rotation yet. Use trusted operator-owned directories,
  backups and stable keys. Corrupt records fail closed. File count/size/timing
  metadata remains visible to the OS; file deletion is not secure erasure.
- Supported input: explicit regular non-symlink UTF-8 TXT, Markdown and
  CSV files (CSV/Markdown treated as original text without interpreting
  markup, formulas, embedded content or links). Reject binary/invalid
  UTF-8, empty content, unsupported formats, >2 MiB and changed files.
  Maximum 100 documents per store. Originals are not edited or deleted.
- Chunking: maximum 1,200 Unicode code points per chunk, 160-code-point
  overlap, whitespace-boundary preference in the final quarter. Each chunk
  has deterministic document-ID/ordinal, filename, exact original UTF-8
  byte start/end (end exclusive) and inclusive 1-based LF line ranges.
  This is a deterministic character-based heuristic, not a tokenizer-specific
  or semantic segmentation engine. No content evaluation, embedding or chat.
- List prints decrypted metadata; chunks explicitly prints decrypted text.
  Avoid sharing shell output. Without the key the store is unrecoverable.
  No server/UI file access is enabled by this batch.

## B03/B04 — Local-first embeddings and encrypted vector retrieval

The operator CLI accepts an explicitly selected embedding model and endpoint.
Ollama uses /api/embed with truncation disabled and checks installed inventory
and remote metadata before sending text. OpenAI-compatible servers use
/v1/embeddings with float encoding and validated response indexes. Both
validate batch size, count, finite nonzero norms and dimensions (max 4096).
Batches contain at most eight chunks. No retries, automatically downloaded
models, or provider fallback. The CLI has a ten-minute overall deadline,
with a 45-second HTTP timeout per embedding call.

```sh
archway knowledge index -store ./knowledge -id DOCUMENT_ID -model EMBEDDING_MODEL
archway knowledge indexes -store ./knowledge
archway knowledge search -store ./knowledge -model EMBEDDING_MODEL -query "my question" -limit 5
archway knowledge index -store ./knowledge -id DOCUMENT_ID -model EMBEDDING_MODEL -rebuild
archway knowledge delete-index -store ./knowledge -id DOCUMENT_ID -confirm
```

Default is native Ollama at numeric HTTP loopback 127.0.0.1:11434. An
OpenAI-compatible local server requires -provider openai -endpoint
http://127.0.0.1:PORT (optional /v1) and -model MODEL. Native Ollama must
have the model installed and rejects known remote metadata and cloud
aliases. A loopback service could itself proxy requests or change models;
Archway cannot prove offline execution. For sensitive content configure
the runtime offline and use OS-level network controls.

Cloud calls are supported ONLY through the compatible adapter with
-execution cloud -allow-cloud on each index/search invocation, an explicit
HTTPS public endpoint, and an explicit model. Optional
ARCHWAY_EMBEDDING_API_KEY is sent as bearer auth to the selected cloud
origin. Local compatible auth requires -use-token explicitly; by default
a cloud token in the environment is not sent to local runtimes. These
standalone CLI commands do not use gateway routes or gateway client policy:
their own local-first policy reuses the gateway's origin-bound transport
with DNS/IP checks, no redirects or proxy. Cloud selection can transmit
document chunks/query text and incur provider charges. No cloud calls
are made by tests. Provider errors are sanitized; text and token are not
persisted in the index. Query flags and plaintext search outputs may be
visible in shell/process history; use synthetic input for tests.

Each document has at most one encrypted vector record (packed normalized
float32 values, document hash, chunk profile, provider/origin/model/execution
identity, dimensions and count). It reuses the workspace AES-GCM key with
fresh nonce and record-name AAD. It is stored separately from the original
encrypted document. A failed/aborted rebuild leaves the prior index
unchanged; the complete new encrypted record is synced and renamed under the
exclusive store lock. Replacement is atomic where the OS/filesystem supports
it. Indexing rejects >512 chunks per document or whitespace-only chunks.
Deletion of a document removes its vector sidecar first; interrupted
deletion can leave the document without an index, never an orphan that is
returned by search. Delete-index removes only the index and is confirmed.
Corrupt/stale indexes fail closed; explicitly delete-index then rebuild.

Search is bounded exact cosine similarity, not ANN or a third-party vector
database. It searches authenticated indexes matching provider/origin/model/
execution and a common dimension, with at most 4096 vectors and 20 results.
Skipped unindexed/mismatched documents are reported; no matching index or
dimension mismatch fails without silently mixing models. Results preserve
the original source IDs, byte/line ranges and text. A model identifier is
not a content-addressed weights identity: rebuild if the server model
changes. No automatic indexing, database provisioning, chat generation,
or UI changes. Real-model embedding quality and performance remain
unvalidated beyond simulated endpoint contracts.

Reference: https://docs.ollama.com/api/embed and
https://docs.ollama.com/api/openai-embeddings.

## B05/B06 — Private RAG and hybrid retrieval

Existing semantic search is unchanged by default. Hybrid search uses top-20
semantic and Unicode keyword candidates from matching authenticated indexes
and reciprocal rank fusion (k=60). The lexical-only mode scans authenticated
documents, including unindexed documents, with no embedding request, using
unique query-term coverage; it is not BM25, stemming or semantic tokenization.
Both obey the 4096-chunk/vector and 20-result bounds. Hybrid deliberately
does not mix indexes from different embedding identities. Returned scores
have mode-specific semantics, not calibrated relevance probabilities.

```sh
archway knowledge search -store ./knowledge -model EMBEDDING_MODEL -retrieval hybrid -query "payment policy"
archway knowledge search -store ./knowledge -retrieval lexical -query "payment policy"
archway knowledge ask -store ./knowledge -model EMBEDDING_MODEL -gateway http://127.0.0.1:8787 -chat-model ROUTE -query "When is payment due?"
archway knowledge ask -store ./knowledge -retrieval lexical -gateway http://127.0.0.1:8787 -chat-model ROUTE -query "When is payment due?"
```

Ask is a single-turn operator CLI, not a new visible UI or persistent chat
history. Set ARCHWAY_KNOWLEDGE_GATEWAY_KEY to a separate scoped gateway
client key. Default generation requires an authorized **local_only** gateway
or client policy, advertised require-local and require-protected support,
and classified loopback targets. Cloud-capable generation requires
-allow-cloud-generation per invocation, independently of cloud embedding
consent (-execution cloud -allow-cloud). It still requires a protected
gateway/client policy (local_only, cloud_only or hybrid) and classified
targets. The gateway repeats policy checks on the actual chat request and
protected requests disable gateway body logging. The protected request
header also rejects over-limit route trimming rather than discarding
supporting messages. Legacy/older gateways fail closed before source text
is sent. Existing clients and normal chat contracts are unchanged.
Loopback provider egress, upstream retention, and model truthfulness cannot
be proven by Archway. Cloud calls may incur charges.

The generator sends only selected numbered excerpts and question, not
source filenames/paths or database contents. It uses no tools or arbitrary
file access. Whole excerpts are selected under a configurable request-byte
budget (default 16 KiB; 1–32 KiB) and 12-source limit; answer tokens default
512 (64–2048). Advertised route input/context/output limits tighten the
budget; bytes are a conservative heuristic, not exact tokenizer counts.
Gateway route trimming limits remain authoritative. No context-fitting
source or no lexical hits yields a standardized abstention without model
generation. The system message explicitly treats excerpts as untrusted
data; the model response must be bounded JSON containing an answer,
insufficient flag and exact source-number/quote pairs. Unknown, invented,
empty or nonmatching quotes, tool calls and incomplete responses are
rejected. Source filenames, IDs, exact byte spans and inclusive LF lines
are mapped back locally. This verifies references, not claim entailment;
a model can still be influenced by malicious text or make unsupported
claims with real quotes. Do not present it as an injection-proof system.

Offline lexical evaluation uses a local labeled JSON fixture (1–50 cases,
max 256 KiB, document IDs from knowledge list), with recall@k over unique
relevant documents, first-relevant-chunk MRR and hit rate@k. Chunk-level
ranking can return several chunks from one document. For example:

```json
[{"query":"payment policy","relevant_document_ids":["DOCUMENT_ID"]}]
```
```sh
archway knowledge evaluate -store ./knowledge -file ./labels.json -limit 5
```

Synthetic fixtures exercise hybrid ranking, Unicode lexical matching,
abstention, context bounds, exact citations, model response validation,
gateway policy and route trimming. Real corpus/model semantic relevance,
generation quality, adversarial prompt-injection evaluations and device
performance remain release gates. No real provider calls were performed.

## Remaining release gates


PDF/DOCX extraction, OCR, richer format-aware parsing, semantic/token-based
chunking, and visible document controls are follow-on work; do not claim
full RAG until retrieval, grounding, citations and privacy gates pass.
