# B05 — Provider egress and client scope

The original gateway and configs remain usable. Protected modes are opt-in and
the global policy is startup-only. These controls govern Archway's **provider
HTTP connections**, not the whole OS, other programs, or an upstream model
server's traffic.

## Configuration and policy intersection

Set `network_policy` in config.json:
- `legacy` (or omitted): existing endpoint behavior and proxy environment.
- `local_only`: only explicitly `execution: "local"` providers on numeric
  loopback addresses (127.0.0.0/8 or ::1) over HTTP(S). No hostname resolution,
  cloud fallback or proxy for provider traffic.
- `cloud_only`: only explicitly `execution: "cloud"` providers on HTTPS
  whose resolved IPs all pass the public-address policy.
- `hybrid`: permits both of the above. **Cloud fallback is enabled** in this
  mode unless a client key narrows it. Unknown providers are ineligible.

Example (merge with an existing config):

```json
{
  "network_policy": "local_only",
  "providers": [
    {"name":"ollama","type":"openai","execution":"local","base_url":"http://127.0.0.1:11434/v1"},
    {"name":"cloud","type":"openai","execution":"cloud","base_url":"https://api.example.com/v1","key_envs":["CLOUD_API_KEY"]}
  ],
  "body_logs": {"enabled":false}
}
```

The cloud provider may remain configured but cannot be contacted in local-only
mode. If local fails there is no cloud failover. A numeric loopback endpoint
does NOT establish that a model is truly local: its operator must prevent
the model server from forwarding messages externally. Docker loopback means
the gateway's own namespace, not the host. LAN endpoints, hostnames for local
providers, private cloud gateways, HTTP cloud providers and environment HTTP
proxies are intentionally not allowed in protected modes.

At key creation, restrict allowed providers and/or network policy. The global
and client policies intersect; a client cannot widen a global restriction.

```sh
archway keys create -name private-chat -combos hermes -providers ollama -network-policy local_only
```

Existing keys continue to work with their original combo scopes. An empty
provider list means all providers allowed by the global/client policy. Admin
API and CLI support the same scoped-key fields; the admin UI now offers the
execution classification and key network/provider controls. To change an
existing key's scope, revoke and issue a new one. The administrative token is
privileged, so admin tests use the global policy, not an arbitrary client key's
scope. CLI ping uses global policy. Native model listings use global policy;
cloud-only mode disables automatic local model discovery.

## Egress boundary

- One protected HTTP transport per classified upstream origin, no HTTP proxy,
  no redirects, no insecure TLS override. Original hostname remains the TLS
  verification name.
- Cloud DNS answers are checked before connecting; reject mixed public and
  denied addresses. Dial only the validated numeric address, never re-resolve
  the hostname in the socket dial. IPv4-mapped addresses normalize before
  filtering. Private, loopback, link-local, shared, multicast, unspecified and
  reviewed special-use address ranges are denied. See the IANA IPv4 and IPv6
  special-purpose address registries.
- Provider allowlist and network policy apply to aliases, auto strategies,
  direct provider/model requests, retries and fallbacks before provider dispatch.
  If all candidate targets are denied by policy, HTTP 403 with
  `network_policy_denied` (Anthropic-native error shape on Messages).
- Static policy rejects consume no strict budget reservation. A DNS or transport
  rejection after reservation may conservatively retain an unresolved hold;
  follow strict ledger reconciliation. No request body was sent on DNS denial.
- Protected transports are not used for unrelated operator commands such as
  explicitly checking for software updates, or for third-party launched clients.
  Use OS firewall/sandbox policy for an actual machine-wide offline guarantee.

## Credential and logging hardening

- Key mutations take an OS-level sidecar lock across independent Archway CLI
  and gateway/admin processes, reload inside the lock, fsync a unique temporary
  file and atomically rename. The directory is synced on supported Unix systems.
  Concurrent key creation/revocation no longer overwrites a stale snapshot.
  State directory must be controlled by the user; no defense against a malicious
  local administrator, filesystem tampering or network filesystems.
- Key hashes use constant-time comparison. UI-managed provider secrets
  continue to use existing AES-GCM encryption. Provider endpoint/type changes
  get a fresh key pool, so in-flight requests to an old origin cannot pick
  credentials belonging to its replacement. UI-managed provider origin changes require explicitly replacing or clearing saved keys.
- Protected global mode requires body logs off. Client keys with protected
  modes skip body logging even when global legacy logging is enabled. Malformed
  JSON cannot be stored by the key redactor. Redaction by key name in legacy
  body logging is not general secret detection; keep body logs disabled for
  sensitive use. Old logs are not automatically erased.
- Protected upstream non-success response bodies are replaced with generic
  diagnostics; connection/read diagnostics are sanitized. Successful
  inference responses/streams remain intact (not DLP or output filtering).
  Authenticated API responses are no-store; protected mode ignores upstream
  cache directives. Requests retain metadata (including network policy and
  whole-request policy-denial flag), not raw protected prompts or raw upstream
  error responses. User-chosen model names and provider labels still appear in
  metadata. Audit records are ordinary local JSONL, not tamper-proof logs.
- Limit exposure of the admin interface; continue to use TLS for remote access.
  No security proof is implied by a loopback label or a protected transport.

## Validation scope

Linux tests use fake HTTP providers and injected resolver/dial functions
rather than contacting metadata endpoints or real cloud services. Windows and
macOS builds are verified; OS-specific runtime behavior requires CI. Future
work: OS-level egress isolation, maintained address-policy review, per-device
OS keychain, comprehensive secret detection, audit log integrity/retention,
and threat-model review for future MCP/agent execution.
