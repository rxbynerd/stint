# Roadmap

Future features in priority order, with what v1 already reserves for
each. Nothing here is committed work; the list exists so v1 decisions
do not paint any of it into a corner.

## 1. HTML report with charts

`stint report` (subcommand name reserved). Dressage's report package is
the pattern: a single self-contained HTML file via `embed.FS` +
`html/template`, no external assets, native `<details>/<summary>`
drill-down. Input is the day files; no collector changes needed.

## 2. Daily/weekly/monthly rollups and comparisons

`stint rollup` (reserved). Rollups are sums over the record grain
(day × provider × model × dimensions), which the schema was designed
to make a pure GROUP BY — no re-collection. Comparisons (this week vs
last) are two rollups and a subtraction. Likely lands together with or
immediately after the DuckDB store.

## 3. Local DuckDB database

Day files load directly: `read_json('data/*/*.json')` with `UNNEST`
over records; `dimensions` and `tokens` map to native `MAP` columns
(sketch in docs/SCHEMA.md). Prior art: the duckdb-otlp spike and
steeplechase PR #6 (DuckLake for the single-writer problem). The JSON
day files remain the source of truth; DuckDB is a queryable
materialisation.

## 4. Service mode

`stint serve` (reserved). Long-running collection plus ingestion of
push signals: webhooks, billing notification emails, and the
steeplechase OTLP firehose (`claude_code.token.usage`,
`stirrup.harness.tokens.*` — pre-attributed plane-1 metrics with
`session.id`/`user.email` grains). The dimensions map and
`cost_source` vocabulary were sized for those grains; a telemetry
"collector" is additive. One-way dependency rule from steeplechase
holds: the cost plane never reads back from consumers.

## 5. Alerting

Budgets and anomaly thresholds over the collected data (spend per day
per provider vs budget; delta vs trailing average). Depends on rollups
for the baseline arithmetic. Sibling precedent: carousel's budget APIs
and spend caps are the control-plane analogue; stint's alerting is
observational.

## Provider wishlist

- **Cerebras**: re-check inference-docs.cerebras.ai periodically for a
  usage/billing API; until then the fallback paths are documented in
  docs/providers/cerebras.md.
- **Anthropic Claude Code Analytics API**: a second Anthropic surface
  (per-user Claude Code usage) worth reconciling against the org
  usage report.
- **OpenRouter `/models` pricing feed**: live per-model prices as a
  second pricing source alongside the vendored LiteLLM table.
- **OpenAI remaining usage families**: images, audio speeches and
  transcriptions, moderations, vector stores — same wire shape as
  completions; add when spend appears there.
- **Vertex AI / Gemini**: chiron's provider; BigQuery billing export
  is the likely cost surface.
