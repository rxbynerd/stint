# AGENTS.md

Orientation for AI agents (and humans) working on stint.

## What this is

Stint collects token usage and spend from LLM provider billing APIs
into one normalised JSON file per UTC day. It is the pricing side of
the Equestrianism family: stirrup and chiron count tokens and defer
pricing here; steeplechase routes telemetry whose cost plane stint will
eventually ingest (see docs/ROADMAP.md).

## Ground rules

- **Stint is read-only against every provider.** No collector may
  POST/PUT/DELETE to a billing API. `internal/httpx` deliberately only
  implements GET.
- **Money safety.** Cost Explorer bills $0.01 per request: exactly one
  `GetCostAndUsage` call per collect run, pagination never followed,
  retries disabled. Do not weaken this; the regression test asserts
  the call count.
- **Credentials never transit output.** Every log and error path runs
  through `internal/secret.Scrub`; skip/error reasons name environment
  variables, never values. Do not add an output path that bypasses the
  scrubber.
- **Never guess a price.** Unknown model in the table ⇒ tokens-only
  record + warning.
- **Wire types stay in collector packages**; `internal/types` is the
  stable domain model. Changing the day-file JSON needs docs/SCHEMA.md
  and the golden test updated in the same commit, and a
  `SchemaVersion` bump if breaking.
- **Tests never touch the network.** Shape-A collectors use httptest
  via `WithBaseURL`; shape-B collectors use hand-written fakes of
  narrow SDK interfaces. Live verification is the build-tagged smoke
  tests (`just smoke`), never CI.

## Package map

| Package | Responsibility |
|---|---|
| `cmd/stint` | `os.Exit(cli.Execute())`, nothing else |
| `internal/cli` | cobra tree, flags, exit codes (0-4 contract), provider registry |
| `internal/config` | fail-loud `STINT_*` env registry |
| `internal/types` | day-file domain model, `SchemaVersion` |
| `internal/collector` | the seam interface (no implementations) |
| `internal/collector/<p>` | one provider each; anthropic/openai/openrouter are API-shaped, bedrock/azure are telemetry×pricing-shaped, cerebras is an unsupported stub |
| `internal/collect` | concurrent orchestrator, pure over the seam |
| `internal/store` | day-file paths, atomic writes, merge-by-provider |
| `internal/pricing` | vendored LiteLLM table, lookup normalisation, staleness |
| `internal/secret` | Scrub + slog handler wrapper |
| `internal/httpx` | shared GET/retry/pagination plumbing |

## Commands

```sh
just ci               # build, vet, test, race, lint — must be green before every commit
just collect [ARGS]   # op run wrapped collection
just smoke            # live shape tests (needs stint.env; one run costs $0.01 of Cost Explorer)
just refresh-pricing  # update the vendored price table (commit the result)
```

## Conventions

Commits `<area>: <imperative>` lowercase, body explains why. British
English, impersonal, no emojis. golangci-lint config is committed;
`std-error-handling` exclusions are deliberate. Docs: normative spec in
docs/PROPOSAL.md, schema in docs/SCHEMA.md, decisions in
docs/DECISIONS.md, per-provider notes in docs/providers/.
