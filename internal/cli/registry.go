package cli

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/collector/anthropic"
	"github.com/rxbynerd/stint/internal/collector/azure"
	"github.com/rxbynerd/stint/internal/collector/bedrock"
	"github.com/rxbynerd/stint/internal/collector/cerebras"
	"github.com/rxbynerd/stint/internal/collector/openai"
	"github.com/rxbynerd/stint/internal/collector/openrouter"
	"github.com/rxbynerd/stint/internal/config"
	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

// Entry is one provider in the registry: its collector plus the
// metadata `stint providers` displays.
type Entry struct {
	Collector collector.Collector
	// EnvVars names the environment variables the collector reads, for
	// the providers table. Cloud collectors also note CLI session
	// prerequisites in Note.
	EnvVars []string
	Note    string
}

// builtinRegistry assembles every implemented collector from resolved
// config. Collector packages are appended here as they land; the order
// fixes the display order of `stint providers`.
func builtinRegistry(cfg *config.Config) []Entry {
	var entries []Entry

	var anthropicOpts []anthropic.Option
	if cfg.AnthropicBaseURL != "" {
		anthropicOpts = append(anthropicOpts, anthropic.WithBaseURL(cfg.AnthropicBaseURL))
	}
	entries = append(entries, Entry{
		Collector: anthropic.New(cfg.AnthropicAdminKey, anthropicOpts...),
		EnvVars:   []string{"STINT_ANTHROPIC_ADMIN_KEY"},
		Note:      "Admin API usage and cost reports (admin key)",
	})

	var openaiOpts []openai.Option
	if cfg.OpenAIBaseURL != "" {
		openaiOpts = append(openaiOpts, openai.WithBaseURL(cfg.OpenAIBaseURL))
	}
	entries = append(entries, Entry{
		Collector: openai.New(cfg.OpenAIAdminKey, openaiOpts...),
		EnvVars:   []string{"STINT_OPENAI_ADMIN_KEY"},
		Note:      "organization usage and costs APIs (admin key)",
	})

	var openrouterOpts []openrouter.Option
	if cfg.OpenRouterBaseURL != "" {
		openrouterOpts = append(openrouterOpts, openrouter.WithBaseURL(cfg.OpenRouterBaseURL))
	}
	entries = append(entries, Entry{
		Collector: openrouter.New(cfg.OpenRouterManagementKey, cfg.OpenRouterKey, time.Now, openrouterOpts...),
		EnvVars:   []string{"STINT_OPENROUTER_MANAGEMENT_KEY", "STINT_OPENROUTER_KEY"},
		Note:      "daily activity rollups (30-day retention: collect daily)",
	})

	entries = append(entries, bedrockEntry(cfg))
	entries = append(entries, azureEntry(cfg))

	entries = append(entries, Entry{
		Collector: cerebras.New(),
		EnvVars:   []string{"STINT_CEREBRAS_KEY"},
		Note:      "no usage or billing API; see docs/providers/cerebras.md",
	})

	return entries
}

// bedrockEntry builds the Bedrock collector, or an unavailable stub
// when regions are unconfigured or construction fails. Regions are the
// explicit enable switch: an unconfigured machine never touches the
// AWS credential chain.
func bedrockEntry(cfg *config.Config) Entry {
	entry := Entry{
		EnvVars: []string{"STINT_BEDROCK_REGIONS", "AWS_PROFILE"},
		Note:    "CloudWatch token metrics priced by table, reconciled against Cost Explorer",
	}
	if len(cfg.BedrockRegions) == 0 {
		entry.Collector = unavailable{
			provider: types.ProviderBedrock,
			reason:   "set STINT_BEDROCK_REGIONS to enable (and authenticate with aws sso login)",
		}
		return entry
	}
	prices, err := pricing.Load(cfg.PricingFile)
	if err != nil {
		entry.Collector = unavailable{provider: types.ProviderBedrock, reason: fmt.Sprintf("pricing table: %v", err)}
		return entry
	}
	c, err := bedrock.NewFromConfig(context.Background(), cfg.BedrockRegions, prices)
	if err != nil {
		slog.Warn("bedrock collector unavailable", "err", err)
		entry.Collector = unavailable{provider: types.ProviderBedrock, reason: err.Error()}
		return entry
	}
	entry.Collector = c
	return entry
}

// azureEntry builds the Azure collector, or an unavailable stub when
// the configuration or credential chain is not usable. Construction is
// only attempted once the operator has configured the provider, so an
// unconfigured machine never touches the Azure credential chain.
func azureEntry(cfg *config.Config) Entry {
	entry := Entry{
		EnvVars: []string{"STINT_AZURE_SUBSCRIPTION_ID", "STINT_AZURE_RESOURCE_IDS", "STINT_AZURE_DEPLOYMENT_MODELS"},
		Note:    "Monitor token metrics priced by table, reconciled against Cost Management",
	}
	if cfg.AzureSubscriptionID == "" || len(cfg.AzureResourceIDs) == 0 {
		entry.Collector = unavailable{
			provider: types.ProviderAzure,
			reason:   "set STINT_AZURE_SUBSCRIPTION_ID and STINT_AZURE_RESOURCE_IDS to enable (and authenticate with az login)",
		}
		return entry
	}
	prices, err := pricing.Load(cfg.PricingFile)
	if err != nil {
		entry.Collector = unavailable{provider: types.ProviderAzure, reason: fmt.Sprintf("pricing table: %v", err)}
		return entry
	}
	c, err := azure.NewFromDefaultCredential(cfg.AzureSubscriptionID, cfg.AzureResourceIDs, cfg.AzureDeploymentModels, prices)
	if err != nil {
		slog.Warn("azure collector unavailable", "err", err)
		entry.Collector = unavailable{provider: types.ProviderAzure, reason: err.Error()}
		return entry
	}
	entry.Collector = c
	return entry
}

// unavailable is a placeholder collector for providers whose
// construction was skipped or failed; it always reports itself
// unavailable with the recorded reason.
type unavailable struct {
	provider types.Provider
	reason   string
}

func (u unavailable) Provider() types.Provider  { return u.provider }
func (u unavailable) Available() (bool, string) { return false, u.reason }
func (u unavailable) Collect(context.Context, types.Day) (collector.Result, error) {
	return collector.Result{}, fmt.Errorf("%s: %s", u.provider, u.reason)
}
