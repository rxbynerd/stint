// Package cli is stint's cobra command tree. It stays thin: flag
// parsing, config resolution, and exit-code mapping live here; the
// work happens in collect, store, and the collector packages.
package cli

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/rxbynerd/stint/internal/config"
	"github.com/rxbynerd/stint/internal/secret"
)

// Exit codes, part of stint's contract with schedulers and scripts.
const (
	ExitOK      = 0 // every selected provider collected successfully
	ExitUsage   = 1 // usage, configuration, or infrastructure errors
	ExitPartial = 2 // at least one collector failed or was partial; day file still written
	ExitNoData  = 3 // every attempted collector failed; status-only day file written
	ExitBlocked = 4 // blocked pre-flight: --strict or explicit selection with a missing credential
)

const exitCodeHelp = `Exit codes:
  0  collection succeeded for every selected provider
  1  usage, configuration, or infrastructure errors
  2  partial collection: at least one provider failed; the day file was still written
  3  no usable data: every attempted provider failed; a status-only day file was written
  4  blocked pre-flight before any network call (--strict, or a provider named in --providers, with a missing credential)`

// ExitError carries a process exit code with its cause, so Execute can
// map failures onto the documented contract.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// Version is stamped by the release build; "dev" otherwise.
var Version = "dev"

// App carries the seams the commands run against. Production wiring is
// the zero value plus defaults applied in Run; tests substitute fakes.
type App struct {
	Stdout, Stderr io.Writer
	Environ        []string
	Now            func() time.Time
	// Registry builds every known provider entry from resolved config.
	// nil means the built-in registry.
	Registry func(cfg *config.Config) []Entry
}

// Execute is the production entry point; it returns main's exit code.
func Execute() int {
	app := &App{
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Environ: os.Environ(),
		Now:     time.Now,
	}
	return app.Run(os.Args[1:])
}

// Run executes args and maps errors onto the exit-code contract.
func (a *App) Run(args []string) int {
	if a.Registry == nil {
		a.Registry = builtinRegistry
	}
	slog.SetDefault(slog.New(secret.NewScrubHandler(
		slog.NewTextHandler(a.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))))

	root := a.rootCmd()
	root.SetArgs(args)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	if err := root.Execute(); err != nil {
		// Scrubbed like every other output path: provider API error
		// bodies can quote request headers.
		fmt.Fprintln(a.Stderr, "stint:", secret.Scrub(err.Error()))
		if exitErr, ok := errors.AsType[*ExitError](err); ok {
			return exitErr.Code
		}
		return ExitUsage
	}
	return ExitOK
}

func (a *App) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "stint",
		Short:         "Collect token usage and spend from LLM provider billing APIs",
		Long:          "Stint collects token usage and spend from LLM provider billing APIs,\nnormalises the results, and writes one JSON file per UTC day.\n\n" + exitCodeHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(a.collectCmd())
	root.AddCommand(a.providersCmd())
	root.AddCommand(a.pricingCmd())
	root.AddCommand(a.versionCmd())
	return root
}

func (a *App) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the stint version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintf(cmd.OutOrStdout(), "stint %s\n", Version)
			return nil
		},
	}
}

// loadConfig resolves the environment, mapping failures to exit 1.
func (a *App) loadConfig() (*config.Config, error) {
	cfg, err := config.Load(a.Environ)
	if err != nil {
		return nil, &ExitError{Code: ExitUsage, Err: err}
	}
	return cfg, nil
}
