# OpenRouter

Shape A: native per-model daily activity, priced by OpenRouter itself.

## Credential

A **management key** (`sk-or-…`, minted at
openrouter.ai/settings/management-keys) in
`STINT_OPENROUTER_MANAGEMENT_KEY` drives the activity and credits
endpoints. Management keys cannot call completion endpoints — they
exist for exactly this kind of automation. Optionally, a regular
inference key in `STINT_OPENROUTER_KEY` enables the `/key` usage
cross-check.

## Endpoints

| Surface | Endpoint | Notes |
|---|---|---|
| Activity | `GET /api/v1/activity?date=YYYY-MM-DD` | daily rollups per model/endpoint; **trailing 30 completed UTC days only** |
| Credits | `GET /api/v1/credits` | non-fatal cross-check; total credits/usage |
| Key usage | `GET /api/v1/key` | regular key; non-fatal cross-check of usage_daily |

## The retention rule

Activity covers only the trailing 30 days. A requested day older than
that is refused before any network call, with an error saying why.
**This is the reason stint should run on a daily schedule** — a missed
month is unrecoverable data loss for this provider alone. OpenRouter
suggests waiting ~30 minutes after the UTC day boundary before pulling
"yesterday", which stint's default (collect yesterday, whenever run)
comfortably satisfies for any normal schedule.

## Mapping notes

- `usage` is USD and native — no pricing table involved.
- `prompt/completion/reasoning_tokens` → `input`/`output`/`reasoning`;
  zero classes omitted. `provider_name` is kept as the
  `upstream_provider` dimension.
- BYOK inference spend (`byok_usage_inference`) becomes a separate
  record tagged `byok=true`, so credit spend and bring-your-own-key
  spend stay distinguishable.
- Rows whose `date` disagrees with the requested day are skipped with
  a warning.
- The wire schema was assembled from documentation snippets flagged
  provisional by research; the smoke test is the live verifier and its
  log answers which key scope `/credits` accepts.
