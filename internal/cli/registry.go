package cli

import (
	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/collector/openai"
	"github.com/rxbynerd/stint/internal/config"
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

	var openaiOpts []openai.Option
	if cfg.OpenAIBaseURL != "" {
		openaiOpts = append(openaiOpts, openai.WithBaseURL(cfg.OpenAIBaseURL))
	}
	entries = append(entries, Entry{
		Collector: openai.New(cfg.OpenAIAdminKey, openaiOpts...),
		EnvVars:   []string{"STINT_OPENAI_ADMIN_KEY"},
		Note:      "organization usage and costs APIs (admin key)",
	})

	return entries
}
