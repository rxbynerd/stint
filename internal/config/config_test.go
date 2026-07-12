package config

import (
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		environ []string
		wantErr string // substring; "" means success
		check   func(t *testing.T, c *Config)
	}{
		{
			name:    "empty environment",
			environ: nil,
		},
		{
			name:    "non-stint vars ignored",
			environ: []string{"HOME=/Users/x", "AWS_PROFILE=sandbox", "PATH=/bin"},
		},
		{
			name:    "unknown stint var rejected",
			environ: []string{"STINT_ANTROPIC_ADMIN_KEY=sk-ant-admin01-x"},
			wantErr: "unknown environment variable STINT_ANTROPIC_ADMIN_KEY",
		},
		{
			name:    "anthropic key wrong shape",
			environ: []string{"STINT_ANTHROPIC_ADMIN_KEY=sk-ant-api03-regularkey"},
			wantErr: `expected prefix "sk-ant-admin"`,
		},
		{
			name:    "openai project key rejected with guidance",
			environ: []string{"STINT_OPENAI_ADMIN_KEY=sk-proj--abc123"},
			wantErr: "cannot call the organization usage APIs",
		},
		{
			name:    "openrouter key wrong shape",
			environ: []string{"STINT_OPENROUTER_MANAGEMENT_KEY=sk-abc123"},
			wantErr: `expected prefix "sk-or-"`,
		},
		{
			name:    "set but empty treated as unset",
			environ: []string{"STINT_OPENAI_ADMIN_KEY="},
			check: func(t *testing.T, c *Config) {
				if c.OpenAIAdminKey != "" {
					t.Errorf("OpenAIAdminKey = %q, want empty", c.OpenAIAdminKey)
				}
			},
		},
		{
			name: "valid credentials assigned",
			environ: []string{
				"STINT_ANTHROPIC_ADMIN_KEY=sk-ant-admin01-abc",
				"STINT_OPENAI_ADMIN_KEY=sk-admin-def",
				"STINT_OPENROUTER_MANAGEMENT_KEY=sk-or-v1-ghi",
			},
			check: func(t *testing.T, c *Config) {
				if c.AnthropicAdminKey != "sk-ant-admin01-abc" {
					t.Errorf("AnthropicAdminKey = %q", c.AnthropicAdminKey)
				}
				if c.OpenAIAdminKey != "sk-admin-def" {
					t.Errorf("OpenAIAdminKey = %q", c.OpenAIAdminKey)
				}
				if c.OpenRouterManagementKey != "sk-or-v1-ghi" {
					t.Errorf("OpenRouterManagementKey = %q", c.OpenRouterManagementKey)
				}
			},
		},
		{
			name:    "bedrock regions parsed",
			environ: []string{"STINT_BEDROCK_REGIONS=eu-west-2, us-east-1"},
			check: func(t *testing.T, c *Config) {
				if len(c.BedrockRegions) != 2 || c.BedrockRegions[0] != "eu-west-2" || c.BedrockRegions[1] != "us-east-1" {
					t.Errorf("BedrockRegions = %v", c.BedrockRegions)
				}
			},
		},
		{
			name:    "bedrock region malformed",
			environ: []string{"STINT_BEDROCK_REGIONS=London"},
			wantErr: "is not an AWS region",
		},
		{
			name:    "azure subscription id malformed",
			environ: []string{"STINT_AZURE_SUBSCRIPTION_ID=not-a-uuid"},
			wantErr: "Azure subscription id",
		},
		{
			name: "azure resource ids validated",
			environ: []string{
				"STINT_AZURE_SUBSCRIPTION_ID=38668cac-1ce2-4d2b-9b8a-430b2e8388e4",
				"STINT_AZURE_RESOURCE_IDS=/subscriptions/38668cac-1ce2-4d2b-9b8a-430b2e8388e4/resourceGroups/rg/providers/Microsoft.CognitiveServices/accounts/acct",
			},
			check: func(t *testing.T, c *Config) {
				if len(c.AzureResourceIDs) != 1 {
					t.Errorf("AzureResourceIDs = %v", c.AzureResourceIDs)
				}
			},
		},
		{
			name:    "azure resource id malformed",
			environ: []string{"STINT_AZURE_RESOURCE_IDS=/something/else"},
			wantErr: "not a Cognitive Services resource id",
		},
		{
			name:    "deployment map parsed",
			environ: []string{"STINT_AZURE_DEPLOYMENT_MODELS=gpt-prod=gpt-5.4,nano=gpt-5.4-nano"},
			check: func(t *testing.T, c *Config) {
				if c.AzureDeploymentModels["gpt-prod"] != "gpt-5.4" || c.AzureDeploymentModels["nano"] != "gpt-5.4-nano" {
					t.Errorf("AzureDeploymentModels = %v", c.AzureDeploymentModels)
				}
			},
		},
		{
			name:    "deployment map malformed",
			environ: []string{"STINT_AZURE_DEPLOYMENT_MODELS=justadeployment"},
			wantErr: "not a deployment=model pair",
		},
		{
			name:    "https base url accepted",
			environ: []string{"STINT_ANTHROPIC_BASE_URL=https://api.anthropic.com"},
		},
		{
			name:    "loopback http base url accepted",
			environ: []string{"STINT_OPENAI_BASE_URL=http://127.0.0.1:8080"},
		},
		{
			name:    "non-loopback http base url rejected",
			environ: []string{"STINT_OPENROUTER_BASE_URL=http://internal.example.com"},
			wantErr: "loopback only",
		},
		{
			name:    "credential value never echoed in errors",
			environ: []string{"STINT_OPENAI_ADMIN_KEY=sk-proj--supersecretvalue"},
			wantErr: "STINT_OPENAI_ADMIN_KEY",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(tt.environ)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() = nil error, want %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %q, want to contain %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "supersecretvalue") {
					t.Fatalf("Load() error echoed a credential value: %q", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}
