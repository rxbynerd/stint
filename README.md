# stint

Equestrianism's cost reporting/attribution tool. Stint collects token usage
and spend from LLM provider billing APIs (Anthropic, OpenAI, OpenRouter,
AWS Bedrock, Azure OpenAI), normalises the results, and writes one JSON
file per UTC day.

Sibling projects record token usage but defer pricing here: stirrup and
chiron count tokens; stint prices them.

Under construction — the full README lands with the v1 documentation set.

## Build

```sh
just ci     # build, vet, test, race, lint
```
