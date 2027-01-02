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

## Planned next increments

- B05: optional llama.cpp and additional local runtime adapters.
- B06: verified local runtime/model provenance, distribution and real-device QA.

M1 packaging and production signing are separate release gates.
