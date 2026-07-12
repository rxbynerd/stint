package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rxbynerd/stint/internal/pricing"
	"github.com/rxbynerd/stint/internal/types"
)

func (a *App) pricingCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pricing",
		Short: "Inspect the vendored price table",
	}

	var provider string
	lookup := &cobra.Command{
		Use:   "lookup MODEL",
		Short: "Show how a model's per-token price resolves",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			table, err := pricing.Load(cfg.PricingFile)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			if warning := table.Staleness(a.Now().UTC()); warning != "" {
				fmt.Fprintln(a.Stderr, "stint: warning:", warning)
			}

			price, ok := table.Lookup(types.Provider(provider), args[0])
			if !ok {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf(
					"no price for model %q as provider %q in %s", args[0], provider, table.Source())}
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "model:        %s\n", args[0])
			fmt.Fprintf(out, "provider:     %s\n", provider)
			fmt.Fprintf(out, "input:        $%.10g/token\n", price.InputPerToken)
			fmt.Fprintf(out, "output:       $%.10g/token\n", price.OutputPerToken)
			if price.CacheReadPerToken > 0 {
				fmt.Fprintf(out, "cache read:   $%.10g/token\n", price.CacheReadPerToken)
			}
			if price.CacheWritePerToken > 0 {
				fmt.Fprintf(out, "cache write:  $%.10g/token\n", price.CacheWritePerToken)
			}
			fmt.Fprintf(out, "pricing_ref:  %s\n", price.Ref)
			return nil
		},
	}
	lookup.Flags().StringVar(&provider, "provider", "bedrock", "provider whose model namespace to resolve in")
	cmd.AddCommand(lookup)
	return cmd
}
