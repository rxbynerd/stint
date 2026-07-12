# CLAUDE.md

Read AGENTS.md first — package map, ground rules (money safety,
read-only posture, scrubbing), and commands.

Normative references, in precedence order:

1. docs/SCHEMA.md — the day-file contract; golden-tested
2. docs/PROPOSAL.md — the v1 spec
3. docs/DECISIONS.md — why things are the way they are
4. docs/providers/*.md — per-provider endpoints, auth, and gotchas

Sharp edges:

- `just ci` must be green before every commit; do not pipe it through
  `tail` in a `&&` chain (the pipe masks its exit status).
- Provider wire shapes for Anthropic/OpenAI/OpenRouter were built from
  documentation; the build-tagged smoke tests are the live verifiers.
  If a smoke test disagrees with a fixture, the fixture is wrong —
  update it and note the finding in the provider doc.
- The store merges by provider on re-runs. If you change what a
  collector emits, re-collecting a day replaces that provider's rows
  only; old rows from other providers persist by design.
