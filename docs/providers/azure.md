# Azure OpenAI

Shape B: telemetry tokens × pricing table, reconciled against Cost
Management.

## Credential

`DefaultAzureCredential` — locally, `az login`. Configuration:

```sh
STINT_AZURE_SUBSCRIPTION_ID=<uuid>
STINT_AZURE_RESOURCE_IDS=/subscriptions/…/providers/Microsoft.CognitiveServices/accounts/<name>[,…]
# only for deployments whose name differs from their model:
STINT_AZURE_DEPLOYMENT_MODELS=my-deploy=gpt-5.4
```

Discover resource ids with `az cognitiveservices account list`. RBAC:
**Monitoring Reader** (metrics) and **Cost Management Reader** (spend)
at subscription or resource-group scope.

## Surfaces

- **Azure Monitor metrics** on `Microsoft.CognitiveServices/accounts`:
  `ProcessedPromptTokens` (input) and `GeneratedTokens` (output),
  interval P1D, aggregation Total, split by the `ModelDeploymentName`
  dimension. Retention is ~93 days at full granularity.
- **Cost Management Query API** on the subscription scope: ActualCost,
  daily, filtered `ServiceName eq 'Cognitive Services'`, grouped by
  `ResourceId`. Columns are resolved by name — their order is not
  contractual. The API throttles aggressively; the SDK honours
  Retry-After internally.

## Mapping notes

- Deployments are conventionally named after their model (true of this
  subscription's `gpt-5.4`, `gpt-5.4-mini`, `gpt-5.4-nano`
  deployments), so unmapped deployments fall back to their own name as
  the model id; `STINT_AZURE_DEPLOYMENT_MODELS` overrides where names
  differ.
- Zero cost rows produce a warning rather than an error: some
  subscriptions bill Azure OpenAI under a service name other than
  "Cognitive Services" — verify against the portal if the native total
  stays zero while tokens flow. (Unresolved on this subscription:
  live verification on 2026-07-12 queried 1 June–11 July grouped by
  ServiceName and found only Log Analytics and Storage rows — no
  Azure OpenAI spend at all in the window, so the filter name is
  unconfirmed either way. Re-check once real deployment traffic
  accrues cost.)
- **This subscription bills in GBP.** Native cost rows carry their
  billed currency, and the collector warns that the reconciliation
  delta compares USD estimates against a non-USD native total —
  indicative only until FX presentation lands (ROADMAP).
- Per-model cost is always `estimated`; the per-resource native rows
  and the reconciliation delta are the ground truth.
