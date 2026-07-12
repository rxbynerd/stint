# stint

Equestrianism's cost reporting/attribution tool. Stint collects token
usage and spend from LLM provider billing APIs, normalises the results,
and writes one JSON file per UTC day.

Sibling projects record token usage but defer pricing here: stirrup and
chiron count tokens; stint prices them. Steeplechase's telemetry cost
plane is a future ingestion source (docs/ROADMAP.md).

## Providers

| Provider | Usage | Cost | Notes |
|---|---|---|---|
| Anthropic | Admin API usage report | Admin API cost report (native) | admin key |
| OpenAI | organization usage APIs | organization costs API (native) | admin key |
| OpenRouter | activity API | native, per model | management key; 30-day retention — collect daily |
| AWS Bedrock | CloudWatch token metrics | estimated via price table, reconciled against Cost Explorer | SSO profile; Cost Explorer bills $0.01/query |
| Azure OpenAI | Monitor token metrics | estimated via price table, reconciled against Cost Management | az login |
| Cerebras | — | — | no usage/billing API; documented unsupported |

## Prerequisites

- Go 1.26+, [just](https://github.com/casey/just), the 1Password CLI (`op`)
- Cloud sessions where used: `aws sso login --profile <profile>`, `az login`

## Quick start

```sh
cp examples/stint.env stint.env   # edit op:// references to your vault
just build
op run --env-file stint.env -- ./bin/stint providers   # check credential status
op run --env-file stint.env -- ./bin/stint collect     # collect yesterday (UTC)
# or, equivalently:
just collect
```

Day files land in `./data/<year>/<YYYY-MM-DD>.json` (schema:
docs/SCHEMA.md). Re-runs merge by provider, so a provider that was
skipped (missing credential) or lagging (Bedrock's cost feed settles
24–48 h behind) can be re-collected later without losing anything:

```sh
just collect -- --date 2026-07-10 --providers bedrock
```

Backfill a range with `--since`/`--until`. OpenRouter's activity API
only retains 30 days — schedule stint daily to avoid unrecoverable
gaps.

## Commands

```
stint collect     collect one or more UTC days into day files
stint providers   list providers and credential status
stint pricing     inspect the vendored price table (lookup MODEL)
stint version     print the version
```

Exit codes (also in `stint collect --help`):

| Code | Meaning |
|---|---|
| 0 | every selected provider collected successfully |
| 1 | usage, configuration, or infrastructure error |
| 2 | partial collection; day file still written |
| 3 | no usable data; status-only day file written |
| 4 | blocked pre-flight (`--strict` or explicitly selected provider missing credentials) |

## Development

```sh
just ci      # build, vet, test, race, lint
just smoke   # opt-in live shape tests (never CI; one run costs $0.01 of Cost Explorer)
```

Architecture and conventions: AGENTS.md. Schema: docs/SCHEMA.md.
Decisions: docs/DECISIONS.md. Per-provider details: docs/providers/.

## Licence

Apache 2.0.
