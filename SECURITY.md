# Security

## Posture

Stint is read-only against every provider it collects from: the HTTP
layer implements GET only, and the two vendor SDKs are used exclusively
for read APIs (CloudWatch/Cost Explorer queries; Monitor metrics and
Cost Management queries). It writes only to the local output directory.

## Credentials

Credentials arrive as environment variables, resolved at run time by
`op run` from 1Password references — keys never touch disk. The config
layer validates shape but never echoes values; skip and error reasons
name the variable, not its content. Every log and error output path is
wrapped by a scrubbing handler (`internal/secret`) covering the key
shapes stint handles (Anthropic admin, OpenAI admin/project, OpenRouter,
Cerebras, AWS) plus bearer tokens, JWTs, and a high-entropy backstop.

Admin-tier keys (Anthropic `sk-ant-admin…`, OpenAI `sk-admin…`) read
organisation-wide usage and cost data but cannot call inference
endpoints. Scope 1Password items accordingly and rotate on suspicion.

## Supply chain

CI actions are pinned to full commit SHAs. golangci-lint is version-
pinned. The vendored price table records source URL, fetch date, and
sha256; refreshes are reviewable commits.

## Reporting

Open a GitHub issue at github.com/rxbynerd/stint (or contact the owner
directly for anything sensitive).
