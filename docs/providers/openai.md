# OpenAI

Shape A: native usage and cost APIs.

## Credential

An **Admin API key** (`sk-admin…`), minted at
platform.openai.com → Settings → Organization → Admin keys, held in
`STINT_OPENAI_ADMIN_KEY`. Project keys (`sk-proj-…`) and legacy user
keys cannot call the organization endpoints; the config layer rejects
them by prefix before any network call. Admin keys conversely cannot
call inference endpoints.

## Endpoints

| Surface | Endpoint | Granularity |
|---|---|---|
| Completions usage | `GET /v1/organization/usage/completions` | 1m/1h/1d buckets; stint uses 1d |
| Embeddings usage | `GET /v1/organization/usage/embeddings` | same |
| Costs | `GET /v1/organization/costs` | 1d only, ≤180 buckets |

Times are unix seconds; pagination is cursor-based (`has_more` /
`next_page` → `page`). Usage is grouped by `project_id`, `model`,
`api_key_id`; costs by `project_id`, `line_item`.

## Mapping notes

- `input_tokens` **includes** the cached subset; stint subtracts
  `input_cached_tokens` so `input` means uncached and classes stay
  disjoint (`cache_read` carries the cached count).
- `batch: true` rows carry `service_tier: "batch"` as a dimension.
- Cost rows have no model; `line_item` is the closest proxy and is
  kept as a dimension.

## Deferred

Sibling usage families (images, audio speeches/transcriptions,
moderations, vector stores) share the wire shape and can be added when
spend appears there. Admin-data freshness is undocumented by OpenAI;
measure via the smoke test before trusting same-day figures.
