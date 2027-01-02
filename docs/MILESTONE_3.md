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

## Planned next batches

| Batch | Scope |
|---|---|
| B03 | Embedding provider contract, local-first policy, dimension validation, bounded batching |
| B04 | Persistent encrypted index/vector storage and retrieval; rebuild and deletion consistency |
| B05 | Gateway-backed document chat with source ranges and explicit cloud consent |
| B06 | Hybrid lexical/vector retrieval, evaluation, prompt-injection defenses, privacy tests |

PDF/DOCX extraction, OCR, richer format-aware parsing, semantic/token-based
chunking, and visible document controls are follow-on work; do not claim
full RAG until retrieval, grounding, citations and privacy gates pass.
