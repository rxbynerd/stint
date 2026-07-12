# Stint v1 proposal

Normative spec for the first version. The schema contract lives in
SCHEMA.md; reasoning lives in DECISIONS.md; this document describes
what v1 is and does.

## Problem

Token cost is the primary constraint on LLM adoption across the
Equestrianism projects. Stirrup and chiron record token usage but
deliberately do not price it; providers each expose spend through a
different API (or none), in different shapes, behind different
credentials. There is no single place to ask "what did yesterday
cost?".

## v1 scope

A local CLI that:

1. polls each configured provider's usage/cost surfaces for one UTC
   day (default: yesterday, the last complete day);
2. normalises everything into one record grain — (day, provider,
   model, dimensions) with a token-class map and an optional cost —
   without fabricating joins the upstream APIs do not support;
3. writes one JSON day file per day, atomically, merging by provider
   on re-runs;
4. reports per-provider outcomes (ok / partial / skipped /
   unsupported / error) both in the day file and via the exit-code
   contract (0–4, chiron convention).

Credentials arrive as environment variables resolved by `op run` from
1Password; missing credentials skip the provider unless it was
explicitly selected or `--strict` was passed, in which case the run
blocks pre-flight before any network call.

## Provider matrix

Two collector shapes behind one seam:

**Shape A — native usage + cost APIs.** Anthropic (Admin API usage and
cost reports), OpenAI (organization usage and costs, admin key),
OpenRouter (activity rollups, management key; 30-day retention makes
daily collection load-bearing).

**Shape B — telemetry tokens × pricing table, reconciled.** Bedrock
(CloudWatch token metrics per model; Cost Explorer daily total as
native ground truth — one billable call per run) and Azure OpenAI
(Monitor token metrics per deployment; Cost Management per-resource
ActualCost). Per-model cost is `estimated` with a `pricing_ref` into
the vendored LiteLLM table; the reconciliation block records the
estimate/native delta.

**Unsupported.** Cerebras has no usage or billing API; a stub keeps it
visible as `unsupported` (providers/cerebras.md documents fallbacks).

## Out of scope for v1

HTML reports, rollups, DuckDB, service mode, alerting (ROADMAP.md, in
that order); multi-org/multi-subscription; non-USD presentation;
sub-day buckets (schema reserves additive fields); OpenAI's remaining
usage families; ARM auto-discovery of Azure resources.

## Operational assumptions

Single organisation per provider. `data/` is gitignored; retention is
the operator's concern until DuckDB lands. Day boundary is UTC
everywhere. Collection is idempotent and safe to re-run; scheduling is
the operator's concern (cron, launchd) until service mode.
