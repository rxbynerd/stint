package cli

import (
	"github.com/rxbynerd/stint/internal/collector"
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
	return entries
}
