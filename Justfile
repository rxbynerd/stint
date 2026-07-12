# Stint task runner. Run `just --list` for an overview.

# Build the stint binary into ./bin.
build:
    go build -o bin/stint ./cmd/stint

# Run all tests.
test:
    go test ./...

# Race-detect the whole module; the concurrent packages (collect, store)
# are the reason this recipe exists, but the module is small enough to
# race everything.
test-race:
    go test -race ./...

# Vet the whole module.
vet:
    go vet ./...

# Lint with golangci-lint if installed; fall back to go vet.
lint:
    @if command -v golangci-lint >/dev/null 2>&1; then \
        golangci-lint run ./...; \
    else \
        echo "golangci-lint not found; running go vet instead"; \
        go vet ./...; \
    fi

# Everything CI runs.
ci: build vet test test-race lint

# Refresh the vendored LiteLLM price table and its provenance metadata.
# Commit the result as `pricing: refresh model price table`.
refresh-pricing:
    curl -fsSL https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json \
        -o internal/pricing/data/model_prices.json
    printf '{"source_url":"https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json","fetched_at":"%s","sha256":"%s"}\n' \
        "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
        "$(shasum -a 256 internal/pricing/data/model_prices.json | cut -d' ' -f1)" \
        > internal/pricing/data/metadata.json

# Live shape tests against real provider APIs (never run in CI).
# Requires stint.env (copy examples/stint.env) and 1Password CLI.
smoke:
    op run --env-file stint.env -- go test -tags smoke -run TestSmoke -v ./internal/collector/...

# Collect with credentials resolved from 1Password.
collect *ARGS:
    op run --env-file stint.env -- go run ./cmd/stint collect {{ARGS}}
