# Decisions

Significant choices and the reasoning behind them, in the chiron
tradition: the diff shows what, this file shows why.

## Dual-grain records instead of forced joins

Provider usage APIs and cost APIs group differently (Anthropic: model ×
workspace × api-key for usage, description × workspace for cost;
OpenAI: model × project for usage, line-item × project for cost).
There is no shared key. Fabricating a join would misattribute spend, so
day files carry usage rows and cost rows in one schema and consumers
sum tokens and cost independently. Steeplechase's
`docs/cost-attribution.md` reaches the same conclusion from the
telemetry side: attribute on tokens, price via a book, keep native cost
as ground truth.

## Tokens as an open registered map

A struct field per token class would need a schema change every time a
provider ships a new cache flavour. `map[TokenClass]int64` with a
registered vocabulary (and an `x_<provider>_<name>` escape hatch)
absorbs new classes additively, and DuckDB reads it natively as
`MAP(VARCHAR, BIGINT)`.

## Money as float64 USD, six decimal places

Anthropic returns decimal strings, Cost Explorer returns strings,
OpenAI and OpenRouter return floats. Daily aggregates at personal-to-
team scale sit far inside float64's 15 significant digits, and every
amount is rounded to six decimal places at the edge, which round-trips
exactly. The DuckDB stage will store `DECIMAL(18,6)`. Revisit if
per-request grain ever lands.

## Merge-by-provider re-runs

Two workflows need re-running a day without losing data: backfilling a
provider whose credential arrived late, and refreshing Bedrock after
Cost Explorer settles (24–48 h). The store therefore replaces only the
providers collected in the current run and retains the rest;
`--replace` rewrites wholesale; merging across `schema_version`s is
refused.

## Two collector shapes, one seam

Anthropic, OpenAI, and OpenRouter have native usage+cost APIs; Bedrock
and Azure require joining free telemetry token counts to a pricing
table with a coarse native cost feed for reconciliation. Forcing one
internal structure onto both fights the data model — but both fit one
narrow seam (`Provider`/`Available`/`Collect`), which is all the
orchestrator needs. The shape difference stays inside each collector
package.

## Vendored LiteLLM price table, refresh as a Just recipe

LiteLLM's `model_prices_and_context_window.json` is community-
maintained, covers every provider family stint estimates for, and
would be strictly worse re-implemented by hand. It is vendored with
provenance metadata (source URL, fetch date, sha256) so estimated
costs carry an exact `pricing_ref`. Refresh is `just refresh-pricing`,
not a subcommand: a binary rewriting its own vendored source is the
wrong shape, and the recipe's output is a reviewable commit. Unknown
models are never guessed: tokens-only record plus a warning.

## Dependencies

- `cobra`: the family CLI convention (chiron, dressage).
- `aws-sdk-go-v2` (config, cloudwatch, costexplorer): hand-rolling
  SigV4 against three AWS services is risk without benefit; dressage
  and stirrup set the precedent.
- Azure SDK (azidentity, azquery, armcostmanagement): same reasoning,
  dressage precedent; the alternative is hand-rolled Entra ID flows.
- Everything else is stdlib + hand-rolled HTTP (`internal/httpx`),
  matching stirrup/chiron's no-vendor-SDK rule for LLM provider APIs.

## Cost Explorer money safety

Cost Explorer bills $0.01 per request — the only API stint calls that
costs money to call. The collector makes exactly one call per run,
never follows pagination (single-day, single-metric, ungrouped queries
return one result; a token elicits a warning), and the client is built
with retries disabled. Whether AWS bills per logical call or per page
is unresolved upstream; the single-call rule makes the question moot.

## OpenAI input-token normalisation

OpenAI's `input_tokens` includes the cached subset; stint's `input`
class means uncached input. The collector subtracts
`input_cached_tokens` so token classes stay disjoint and summing never
double-counts. Anthropic reports uncached input directly, so its
mapping is 1:1. This is the kind of per-provider semantic drift the
normalisation layer exists to absorb.

## Day boundary is UTC

Every provider buckets usage in UTC days; stint's `Day` type and file
naming follow. The default collection target is yesterday UTC — the
last complete day — and collecting today warns about partial figures.

## Fail-loud configuration

Unknown `STINT_*` variables and malformed values are startup errors
(steeplechase's DSN philosophy). The OpenAI prefix check exists because
two non-admin OpenAI keys live in the operator's vault, and a wrong key
would otherwise surface as an opaque 403 mid-run. Set-but-empty values
behave as unset because `op run` injects empty strings for references
it cannot resolve.
