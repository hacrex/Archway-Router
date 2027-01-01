# Strict budgeting (opt-in)

The existing Go gateway defaults to legacy budget accounting. Set the startup
configuration field `strict_budget: true` and restart to opt into durable
per-attempt reservation. This is local accounting, not a provider invoice guarantee.

## Configuration

Illustrative prices and bounds only; substitute actual verified provider tariffs
and enforced aggregate token ceilings. Pricing remains USD per million tokens.

```json
{
  "strict_budget": true,
  "budget": {"daily_usd": 5, "monthly_usd": 50},
  "pricing": {
    "provider/model": {
      "in": 1, "out": 2,
      "max_input_tokens": 32000,
      "max_output_tokens": 4000
    },
    "local/model": {"free": true}
  }
}
```

Missing pricing or a zero-rate entry without explicit `free: true` is unknown:
it cannot be dispatched. A paid entry must declare a positive bound for each
billable token category; the bound must cover aggregate usage, including
multiple inputs, reasoning tokens and any implicit provider output. A local
endpoint is not automatically free. Verify it cannot forward to a paid service.
The price table is operator-trusted; unsupported tariffs (cache charges,
per-tool charges, priority tiers, image/audio charges, minimums, taxes etc.)
are outside the model. Do not route those workloads in strict mode unless
the operator can establish a valid token-only bound. Explicit multi-completion
requests and hosted Responses tools are refused; this is not exhaustive provider
capability validation.

## Admission and settlement

- Reserve the full configured upper-bound cost before each outbound attempt,
  including retries/fallbacks. Reservations and settlements are serialized,
  appended and synced to `data_dir/budget-ledger.jsonl`.
- Global, key and combo daily/monthly caps count settled costs plus outstanding
  holds. Daily/monthly boundaries are UTC, attributed to the start of each
  attempt. A known-free route may still be used after a paid cap is reached.
- No new paid or free attempt can use an unknown price or an unavailable ledger.
  The gateway returns a budget denial when no eligible target remains, or 503
  when strict ledger admission fails.
- Only complete usage metadata with an observed successful response/stream
  terminal event reduces a hold to reported token cost. Missing/incomplete
  usage, failed attempts, disconnects and crashes retain the full reservation.
  If reported usage exceeds the bound, the reported cost is recorded: provider
  enforcement of the bound is essential.
- Strict mode disables the direct provider ping/admin test paths and redirects.
  A local data directory has one gateway writer; use a dedicated local disk,
  not a shared/network filesystem or multiple replicas.

## Operator recovery

Stop the gateway before running:

```sh
archway ledger pending -config ./config.json
archway ledger reconcile -config ./config.json -id RESERVATION_ID -actual-usd 0.0123
```

Only reconcile using verified provider billing; never clear an uncertain hold
just to regain budget. The CLI makes no upstream calls. A malformed or torn
journal or a known missing journal fails closed. Preserve the journal and
legacy request history together; restore from verified backups and reconcile
against billing before resuming. Do not manually truncate or delete records.
There is no automated repair, retention or compaction in this tranche.

## Migration and rollback

Existing request JSONL is preserved. Previously recorded positive costs are
imported into accounting on startup; strict-managed history is excluded to
avoid double counting. Historical unknown or unrecorded costs cannot be
reconstructed. New request history includes additive ledger/usage-confidence
fields. Switching strict mode off restores legacy budget behavior, which
does not enforce durable reservations; keep both logs and avoid mixed-mode
operation if strict cost accounting is required. Test on a backup before
enabling in production. Existing clients, endpoints and config formats remain
supported by default.
