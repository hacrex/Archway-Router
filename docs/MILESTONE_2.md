# M2 — Local AI runtime and model lifecycle

## B01/B02: loopback Ollama adapter and operator model lifecycle

Archway retains the existing gateway, routing API, storage, desktop UI and
branding. This first backend increment is an operator CLI, not a desktop
model-manager feature or automatic runtime installation. There are no new
Go dependencies.

```sh
archway runtime status
archway runtime list
archway runtime running
archway runtime pull -model qwen2.5:7b -confirm
archway runtime load -model qwen2.5:7b
archway runtime unload -model qwen2.5:7b
archway runtime delete -model qwen2.5:7b -confirm
```

An existing Ollama service must be running. The default numeric loopback
endpoint is http://127.0.0.1:11434; use -endpoint for another loopback port
or IPv6 address. Remote endpoints, redirects, environment proxies, arbitrary
API paths and custom registry hosts are not supported. Inventory and status
return JSON; pull streams NDJSON progress, with a caller deadline and Ctrl-C
cancellation. Load keeps the model resident for five minutes; unload requests
immediate release. Delete and pull require explicit confirmation. Review each
model's own license, storage and memory requirements before downloading.

The adapter rejects identifiers containing "cloud" conservatively and rejects
remote metadata returned by the daemon before load/unload/delete. Ollama
versions differ in metadata; a local endpoint is NOT proof of offline
execution or an OS-wide network policy. Pull can use the network and disk.
The operator CLI directly manages the daemon, not the gateway's inference
policy. It sends no chat prompts, provider credentials or workspace data.
Do not expose the runtime management surface to remote or untrusted users.

Tests use synthetic loopback servers; no runtime or model is installed,
downloaded or removed as part of tests. Actual hardware/runtime performance
and compatibility require live smoke testing on a machine with Ollama.

## B03: hardware awareness and model-fit estimation

```sh
archway runtime hardware
archway runtime fit -size-bytes 4294967296
```

Linux reads host /proc/meminfo and DRM sysfs, including reported AMD VRAM
and optional system-installed /usr/bin/nvidia-smi NVIDIA telemetry. Windows
uses a fixed system PowerShell/CIM query for memory and GPU names; macOS
uses system sysctl and system_profiler for total RAM and GPU names, including
Apple unified memory identification. Unknown measurements are omitted; GPU
presence does not establish Ollama acceleration. No drivers are installed.
Windows/macOS dedicated/free VRAM and macOS available RAM remain unknown.
Linux reports host capacity, not container/cgroup limits.

Model fit is advisory: stored model bytes + 25% + 1 GiB. Compare with
observed available RAM or available dedicated VRAM on a single device;
never add separate GPUs or double-count shared memory. Context length,
KV cache, backend overhead, quantization and other workloads affect actual
memory use. A likely fit is not a compatibility or performance guarantee.
No models are automatically loaded, recommended for purchase, or downloaded.

## B04: authenticated runtime management backend

Enable explicitly on a numeric loopback gateway with an admin token:

```sh
archway serve -ollama-endpoint http://127.0.0.1:11434
```

Alternatively set ARCHWAY_OLLAMA_ENDPOINT in the gateway environment.
The default remains disabled. The existing gateway/admin credentials,
workspace origin/host checks and routing behavior are preserved. The
gateway refuses this management feature in cloud_only mode; pull requires
ARCHWAY_RUNTIME_ALLOW_PULL=1, a non-local_only gateway policy, and explicit
per-request confirmation. As before, upstream daemon egress is not verified.
Do not expose this admin API through a public reverse proxy.

Existing workspace bridge routes (admin token in X-Archway-Admin,
X-Archway-Workspace: 1, same-origin; JSON for POST):

| Method | Workspace endpoint | Gateway admin endpoint suffix |
|---|---|---|
| GET | /api/runtime/status | /runtime/status |
| GET | /api/runtime/operation | /runtime/operation |
| POST | /api/runtime/start | /runtime/start |
| POST | /api/runtime/cancel | /runtime/cancel |

Start accepts action (pull/load/unload/delete), model, confirm (required for
pull/delete). It returns an operation ID and running state. Poll operation
for progress/terminal state; cancel with {"id":1}. Only one lifecycle operation
is active per gateway, and only the latest operation is retained in memory.
Cancellation requests upstream HTTP cancellation; the daemon may continue work
or have already completed the mutation. Recheck inventory after cancellation.
Health distinguishes ready, degraded and unavailable, with installed/running
models and per-model fit estimates. No endpoint URLs or raw upstream error
bodies are accepted or forwarded. Existing HTML, JS, CSS and branding remain
unchanged; this batch supplies API/CLI integration, not visible new controls.
Native platform and actual Ollama/device verification remain release gates.

## B05: universal runtime adapter and capability-aware discovery

One explicitly selected runtime per management service; routing of multiple
providers remains independent in the existing Go gateway. No server is
installed, started, downloaded or reconfigured by discovery.

| Runtime | Default loopback origin | Read-only discovery | Mutations |
|---|---|---|---|
| Ollama | http://127.0.0.1:11434 | version, installed/running models | existing pull/load/unload/delete |
| llama.cpp | http://127.0.0.1:8080 | OpenAI model catalog and /health | unsupported |
| LM Studio | http://127.0.0.1:1234 | REST v1 inventory and loaded instances; OpenAI catalog fallback on 404 | unsupported |

```sh
archway runtime status -runtime llamacpp
archway runtime list -runtime llamacpp
archway runtime status -runtime lmstudio
archway runtime list -runtime lmstudio
archway runtime running -runtime lmstudio
archway serve -runtime-kind lmstudio -runtime-endpoint http://127.0.0.1:1234
```

Override with -endpoint in the CLI, or ARCHWAY_RUNTIME_KIND and
ARCHWAY_RUNTIME_ENDPOINT for the gateway. Use ARCHWAY_RUNTIME_API_TOKEN for
optional bearer authentication to llama.cpp or LM Studio (not Ollama);
never pass credentials through browser requests. The endpoint must be a
numeric HTTP loopback origin; redirects and proxies remain disabled.
Existing -ollama-endpoint and ARCHWAY_OLLAMA_ENDPOINT still work.
A runtime kind requires an explicit gateway endpoint, and mixed
legacy/generic configuration is rejected. The existing admin and network
policy gates remain in force.

The runtime status API adds runtime, catalog and capabilities (catalog,
installed_known, running_known, lifecycle). Unknown residency or inventory
is not represented as verified absence. LM Studio's native API reports
model size, format, architecture, quantization and loaded instance IDs;
the compatible catalog fallback does not distinguish installed vs running.
Model list is a catalog for the new CLI runtime kinds; Ollama list/running
retain their original output. No genuine runtime versions are invented.
Model-fit estimates for native inventory are advisory and daemon-reported,
not proof of model provenance. Gateway inference uses the existing
OpenAI-compatible provider configuration (local execution, numeric loopback
base URL ending in /v1, and server-advertised model ID). Management discovery
does not automatically create provider routes.

Reference contracts:
- https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md
- https://lmstudio.ai/docs/developer/rest/list
- https://lmstudio.ai/docs/developer/openai-compat/models

## B06: local model file discovery and integrity verification

```sh
archway runtime scan -directory /path/to/models
archway runtime inspect -file /path/to/model.gguf
archway runtime hash -file /path/to/model.gguf
archway runtime verify -file /path/to/model.gguf -sha256 EXPECTED_64_HEX_DIGITS
```

Scan lists candidate GGUF names and sizes (non-recursive, up to 4096
directory entries; excludes symlink entries). Inspect reads bounded
little-endian GGUF v2/v3 metadata only: architecture, model name, license
label, parameter count when declared, context length, quantization/file
type IDs and split markers. Missing metadata is not inferred. It does not
validate tensor descriptors, tensor bytes, model safety or runtime
compatibility. Split files must be verified individually. Header reads
are bounded to 64 MiB; counts, arrays and strings have explicit limits.
No arbitrary file paths are accepted by workspace/admin endpoints.
Use local operator-owned directories; avoid concurrently modified or
adversarial directories.

Hash streams SHA-256 of any explicitly selected regular non-symlink file
(including runtime installers or binaries). Verify requires an independently
trusted expected SHA-256, returns a nonzero exit on mismatch, and never
executes or changes a file. A match alone does not establish publisher
identity, licensing, signature validity or model safety. Authenticity
requires a trusted publisher manifest/signature; no automatic external
fetching, runtime distribution or installation is performed.

Format reference: https://github.com/ggml-org/ggml/blob/master/include/gguf.h

## Release gates still open

- Real-device smoke/compatibility tests using installed Ollama, llama.cpp
  and LM Studio on Windows, macOS and Linux, including actual inference,
  acceleration, residency, resource contention and cancellation.
- Runtime-specific non-Ollama lifecycle support where stable authenticated
  contracts permit it, stronger provenance/signature workflows and
  distribution review. No claim of universal mutation support.
- Existing UI controls are unchanged; management functionality is exposed
  through CLI and authenticated workspace backend APIs only.

M1 packaging and production signing are separate release gates.
