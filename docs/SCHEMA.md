# Day-file schema

Normative reference for the JSON files stint writes. The Go types in
`internal/types` are the implementation of this document; a disagreement
between the two is a bug in one of them.

## File convention

One file per UTC calendar day: `<output>/<YYYY>/<YYYY-MM-DD>.json`
(default output directory `./data`). Files are written atomically and
re-runs merge by provider — see "Merge semantics" below.

## Versioning

`schema_version` (currently `"1"`) changes only on a breaking change:
removing or renaming a field, changing a field's type or meaning, or
removing a value from a closed vocabulary. Additive changes — new
optional fields, new token classes, new dimension keys, new providers,
new statuses — do not bump it. The store refuses to merge into a file
whose `schema_version` differs from its own; `--replace` rewrites the
file instead.

## DayReport

| Field | Type | Notes |
|---|---|---|
| `schema_version` | string | `"1"` |
| `date` | string | UTC day `YYYY-MM-DD`; the partition key |
| `generated_at` | RFC 3339 timestamp | when the file was last written |
| `stint` | object | `{name, version}` of the writing build |
| `providers` | array of ProviderResult | one entry per provider selected for the run, whatever the outcome |
| `records` | array of UsageRecord | the observations |

## ProviderResult

| Field | Type | Notes |
|---|---|---|
| `provider` | string | see provider vocabulary |
| `status` | string | `ok` \| `partial` \| `skipped` \| `unsupported` \| `error` |
| `reason` | string, optional | present for skipped/unsupported/error; names environment variables, never echoes credential values |
| `records` | int | how many records this provider contributed |
| `warnings` | array of string, optional | for example unpriced models, stale pricing table |
| `collected_at` | RFC 3339, optional | absent when no collection was attempted |
| `reconciliation` | object, optional | telemetry-shaped collectors only; `{estimated_total, native_total, delta_pct}` |

## UsageRecord

One record = one observation at the grain (UTC day, provider, model,
dimensions). Records are **dual-grain**:

- **Usage rows** carry `tokens` (and `cost` where a price is known —
  `source: "estimated"` — or the provider prices usage rows natively,
  as OpenRouter does).
- **Cost rows** carry native `cost` and often no `model` or `tokens`,
  because provider cost APIs group differently from their usage APIs
  (Anthropic costs group by description; OpenAI costs by line item).

Consumers sum `tokens` and `cost` independently. Joining the two grains
per row is deliberately unsupported: the underlying APIs do not expose a
common key, and fabricating one would misattribute spend.

| Field | Type | Notes |
|---|---|---|
| `date` | string | UTC day, equals the file's `date` |
| `provider` | string | provider vocabulary |
| `model` | string, optional | provider-native model id; empty on cost-only rows |
| `dimensions` | map string→string, optional | registered keys below |
| `tokens` | map string→int64, optional | token-class vocabulary below |
| `requests` | int64, optional | request count where reported |
| `cost` | Cost, optional | absent ⇒ tokens-only row |

### Cost

| Field | Type | Notes |
|---|---|---|
| `amount` | float64 | USD, at most six decimal places (DuckDB stage stores DECIMAL(18,6)) |
| `currency` | string | `"USD"` in v1 |
| `source` | string | `native` (provider billing API) \| `estimated` (tokens × pricing table) \| `reconciled` (estimate adjusted to a native total) |
| `pricing_ref` | string, optional | provenance of an estimated price, e.g. `litellm@2026-07-01:bedrock/anthropic.claude-sonnet-4-5` |

### Token-class vocabulary (open, registered)

| Class | Meaning |
|---|---|
| `input` | uncached input tokens |
| `output` | output tokens (reasoning included unless reported separately) |
| `cache_read` | cache-hit input tokens |
| `cache_write_5m` | cache creation, 5-minute TTL (Anthropic) |
| `cache_write_1h` | cache creation, 1-hour TTL (Anthropic) |
| `reasoning` | reasoning tokens where reported separately |
| `input_audio`, `output_audio` | audio tokens (OpenAI) |
| `x_<provider>_<name>` | escape hatch for genuinely provider-specific classes |

Consumers must preserve token classes they do not recognise.

### Dimension-key vocabulary (open, registered)

`workspace_id` (Anthropic), `project_id` (OpenAI), `api_key_id`,
`service_tier`, `region` (Bedrock/Azure), `resource_id` (Azure),
`deployment` (Azure), `line_item` (OpenAI cost), `description`
(Anthropic cost). Collectors attach only dimensions the provider
actually reported.

### Provider vocabulary

`anthropic`, `openai`, `openrouter`, `bedrock`, `azure-openai`,
`cerebras`. Grows additively.

## Merge semantics

Re-running `stint collect` for a day that already has a file replaces
the `records` and the `providers` entry of each provider collected in
that run, and leaves other providers' data untouched. This makes re-runs
idempotent and enables late backfill (a provider whose credential
arrived after the first run) and refresh (Bedrock's Cost Explorer data
finalises 24–48 hours behind). `--replace` rewrites the whole file.

## Future: sub-day buckets

Hourly granularity, when it lands, adds optional `bucket_start` /
`bucket_width` fields to UsageRecord. Absent fields mean "whole day" —
an additive change, no version bump.

## Future: DuckDB mapping

The day files are designed to load directly:

```sql
CREATE VIEW records AS
SELECT r.*
FROM read_json('data/*/*.json') d, UNNEST(d.records) AS t(r);
```

`date`/`provider`/`model` become columns; `dimensions` maps to
`MAP(VARCHAR, VARCHAR)`, `tokens` to `MAP(VARCHAR, BIGINT)`; rollups are
`GROUP BY` over that view. This is the plane-1 shape described in
steeplechase's `docs/cost-attribution.md`.
