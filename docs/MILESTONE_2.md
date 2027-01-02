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

## Planned next increments

- B03: hardware-aware memory/GPU capability probes and model fit estimates.
- B04: runtime health, cancellation and lifecycle state integration with the
  existing workspace model-management backend (preserve visible design).
- B05: optional llama.cpp and additional local runtime adapters.
- B06: verified local runtime/model provenance, distribution and real-device QA.

M1 packaging and production signing are separate release gates.
