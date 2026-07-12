# Cerebras

**Unsupported in v1: Cerebras exposes no usage or billing API.**

As of 2026-07, Cerebras Cloud's usage tracking (requests, tokens,
trends by model/project) and billing (credits, invoices) exist in the
web console only (cloud.cerebras.ai). The inference docs publish no
usage, billing, or metrics endpoint, and none was found in third-party
coverage. `STINT_CEREBRAS_KEY` is registered in the config schema for
completeness but nothing reads it.

The collector stub reports the provider as `unsupported` — distinct
from `skipped`, because no credential or configuration change can make
it collect.

## Fallback paths, in preference order

1. **Client-side token accounting.** Cerebras chat completions are
   OpenAI-compatible and every response carries a `usage` object
   (prompt/completion tokens). A caller that records those counts can
   price them via the vendored table (`cerebras/<model>` keys exist in
   LiteLLM). This is estimate-only — there is no invoice-grade figure
   to reconcile against, unlike every other provider.
2. **Harness telemetry.** Once stint's service mode ingests the
   steeplechase OTLP firehose, Cerebras token counts recorded by
   harnesses arrive that way with no Cerebras-specific work.

## Watch

Re-check `inference-docs.cerebras.ai` periodically; if a usage or
billing API ships, the stub becomes a real collector and this document
shrinks to endpoint notes.
