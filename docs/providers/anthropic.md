# Anthropic

Shape A: native usage and cost APIs.

## Credential

An **Admin API key** (`sk-ant-admin…`) in `STINT_ANTHROPIC_ADMIN_KEY`,
sent as `x-api-key` with `anthropic-version: 2023-06-01`. Only
organisation admins can mint one (Console → Settings → Organization).
Regular API keys cannot call the Admin API; admin keys cannot call
inference endpoints. The Admin API requires an Organization plan and is
not available on Claude Platform on AWS.

## Endpoints

| Surface | Endpoint | Granularity |
|---|---|---|
| Usage | `GET /v1/organizations/usage_report/messages` | 1m/1h/1d buckets; stint uses 1d (≤31 buckets per call) |
| Cost | `GET /v1/organizations/cost_report` | 1d only |

Times are RFC 3339; pagination is cursor-based (`has_more` /
`next_page` → `page`). Usage is grouped by `model`, `workspace_id`,
`api_key_id`; cost by `workspace_id`, `description`. Data is fresh
within ~5 minutes; Anthropic recommends polling no more than once per
minute sustained.

## Mapping notes

- Anthropic reports **uncached** input directly, so `input` maps 1:1
  (contrast OpenAI, which requires a subtraction).
- Both cache-write TTL classes are first-class:
  `cache_creation.ephemeral_5m_input_tokens` → `cache_write_5m`,
  `…_1h_…` → `cache_write_1h`.
- Cost amounts arrive as decimal strings of USD and are parsed and
  rounded at the edge. Cost rows keep `description` as a dimension; no
  model is parsed out of it in v1 (schema supports adding one later if
  real payloads prove the parse stable).
- `server_tool_use.web_search_requests` is preserved as a
  request-count-only record rather than an invented token class.
- Priority Tier spend is excluded from the cost report upstream; track
  it via the usage report's `service_tier` group-by (deferred, with
  `context_window`, to a future version).

## Deferred

`service_tier`/`context_window` group-bys; the Claude Code Analytics
API as a second reconciliation surface (ROADMAP).
