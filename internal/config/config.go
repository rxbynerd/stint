// Package config resolves stint's environment variables. The rules are
// fail-loud (steeplechase's DSN philosophy): an unknown STINT_* variable
// is a startup error naming it, and a set-but-malformed value is a
// startup error stating the expected shape. Missing credentials are not
// errors here — collectors report themselves unavailable and the run
// skips them; only --strict or explicit provider selection escalates.
package config

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Config carries every resolved environment value. Credential fields
// are empty when unset; nothing here validates presence, only shape.
type Config struct {
	AnthropicAdminKey       string
	OpenAIAdminKey          string
	OpenRouterManagementKey string
	OpenRouterKey           string
	CerebrasKey             string

	BedrockRegions        []string
	AzureSubscriptionID   string
	AzureResourceIDs      []string
	AzureDeploymentModels map[string]string

	DataDir     string
	PricingFile string

	AnthropicBaseURL  string
	OpenAIBaseURL     string
	OpenRouterBaseURL string
}

// entry describes one known variable: how to validate it and where to
// store it.
type entry struct {
	validate func(value string) error
	assign   func(cfg *Config, value string)
}

var registry = map[string]entry{
	"STINT_ANTHROPIC_ADMIN_KEY": {
		validate: prefixed("sk-ant-admin", "an Anthropic Admin API key"),
		assign:   func(c *Config, v string) { c.AnthropicAdminKey = v },
	},
	"STINT_OPENAI_ADMIN_KEY": {
		validate: prefixed("sk-admin", "an OpenAI Admin API key (project and legacy user keys cannot call the organization usage APIs)"),
		assign:   func(c *Config, v string) { c.OpenAIAdminKey = v },
	},
	"STINT_OPENROUTER_MANAGEMENT_KEY": {
		validate: prefixed("sk-or-", "an OpenRouter management key"),
		assign:   func(c *Config, v string) { c.OpenRouterManagementKey = v },
	},
	"STINT_OPENROUTER_KEY": {
		validate: prefixed("sk-or-", "an OpenRouter API key"),
		assign:   func(c *Config, v string) { c.OpenRouterKey = v },
	},
	"STINT_CEREBRAS_KEY": {
		// Recorded for completeness; no collector uses it in v1
		// because Cerebras exposes no usage or billing API.
		validate: func(string) error { return nil },
		assign:   func(c *Config, v string) { c.CerebrasKey = v },
	},
	"STINT_BEDROCK_REGIONS": {
		validate: regionList,
		assign:   func(c *Config, v string) { c.BedrockRegions = splitList(v) },
	},
	"STINT_AZURE_SUBSCRIPTION_ID": {
		validate: matches(regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`), "an Azure subscription id (UUID)"),
		assign:   func(c *Config, v string) { c.AzureSubscriptionID = v },
	},
	"STINT_AZURE_RESOURCE_IDS": {
		validate: resourceIDList,
		assign:   func(c *Config, v string) { c.AzureResourceIDs = splitList(v) },
	},
	"STINT_AZURE_DEPLOYMENT_MODELS": {
		validate: deploymentMap,
		assign: func(c *Config, v string) {
			c.AzureDeploymentModels = map[string]string{}
			for _, pair := range splitList(v) {
				k, val, _ := strings.Cut(pair, "=")
				c.AzureDeploymentModels[k] = val
			}
		},
	},
	"STINT_DATA_DIR": {
		validate: nonEmpty("a directory path"),
		assign:   func(c *Config, v string) { c.DataDir = v },
	},
	"STINT_PRICING_FILE": {
		validate: nonEmpty("a file path"),
		assign:   func(c *Config, v string) { c.PricingFile = v },
	},
	"STINT_ANTHROPIC_BASE_URL": {
		validate: baseURL,
		assign:   func(c *Config, v string) { c.AnthropicBaseURL = v },
	},
	"STINT_OPENAI_BASE_URL": {
		validate: baseURL,
		assign:   func(c *Config, v string) { c.OpenAIBaseURL = v },
	},
	"STINT_OPENROUTER_BASE_URL": {
		validate: baseURL,
		assign:   func(c *Config, v string) { c.OpenRouterBaseURL = v },
	},
}

// Load resolves cfg from environ (as returned by os.Environ). Every
// STINT_* variable must be known and well-formed; the first offender is
// reported by name. Values never appear in errors.
func Load(environ []string) (*Config, error) {
	cfg := &Config{}
	var stintVars []string
	seen := map[string]string{}
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, "STINT_") {
			continue
		}
		stintVars = append(stintVars, name)
		seen[name] = value
	}
	sort.Strings(stintVars) // deterministic error ordering

	for _, name := range stintVars {
		e, known := registry[name]
		if !known {
			return nil, fmt.Errorf("unknown environment variable %s (typo? known variables: %s)", name, strings.Join(knownVars(), ", "))
		}
		value := seen[name]
		if value == "" {
			// Set-but-empty is treated as unset: op run injects empty
			// strings for op:// references the vault could not resolve,
			// and an empty credential must behave like a missing one.
			continue
		}
		if err := e.validate(value); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		e.assign(cfg, value)
	}
	return cfg, nil
}

func knownVars() []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func prefixed(prefix, what string) func(string) error {
	return func(v string) error {
		if !strings.HasPrefix(v, prefix) {
			return fmt.Errorf("value does not look like %s (expected prefix %q)", what, prefix)
		}
		return nil
	}
}

func matches(re *regexp.Regexp, what string) func(string) error {
	return func(v string) error {
		if !re.MatchString(v) {
			return fmt.Errorf("value does not look like %s", what)
		}
		return nil
	}
}

func nonEmpty(what string) func(string) error {
	return func(v string) error {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("value must be %s", what)
		}
		return nil
	}
}

var reRegion = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-\d$`)

func regionList(v string) error {
	for _, r := range splitList(v) {
		if !reRegion.MatchString(r) {
			return fmt.Errorf("%q is not an AWS region (want a comma-separated list like eu-west-2,us-east-1)", r)
		}
	}
	return nil
}

func resourceIDList(v string) error {
	for _, id := range splitList(v) {
		if !strings.HasPrefix(id, "/subscriptions/") || !strings.Contains(id, "/providers/Microsoft.CognitiveServices/accounts/") {
			return fmt.Errorf("%q is not a Cognitive Services resource id (want /subscriptions/…/providers/Microsoft.CognitiveServices/accounts/…)", id)
		}
	}
	return nil
}

func deploymentMap(v string) error {
	for _, pair := range splitList(v) {
		k, val, ok := strings.Cut(pair, "=")
		if !ok || k == "" || val == "" {
			return fmt.Errorf("%q is not a deployment=model pair (want a comma-separated list like gpt-prod=gpt-5.4)", pair)
		}
	}
	return nil
}

// baseURL accepts https:// anywhere and http:// on loopback only —
// the chiron precedent: tests point collectors at httptest servers,
// production traffic never downgrades.
func baseURL(v string) error {
	u, err := url.Parse(v)
	if err != nil {
		return fmt.Errorf("not a URL: %w", err)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil
		}
		return fmt.Errorf("http:// base URLs are allowed on loopback only (got host %q)", host)
	default:
		return fmt.Errorf("unsupported scheme %q (want https, or http on loopback)", u.Scheme)
	}
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
