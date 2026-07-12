package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

func (a *App) providersCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "providers",
		Short: "List providers and their credential status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			entries := a.Registry(cfg)
			if len(entries) == 0 {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("no providers registered in this build")}
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 2, 4, 2, ' ', 0)
			fmt.Fprintln(w, "PROVIDER\tSTATUS\tCONFIGURATION\tNOTE")
			for _, e := range entries {
				status := "ready"
				note := e.Note
				if ok, reason := e.Collector.Available(); !ok {
					status = "missing"
					if u, isU := e.Collector.(interface{ Unsupported() bool }); isU && u.Unsupported() {
						status = "unsupported"
					}
					if note == "" {
						note = reason
					}
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
					e.Collector.Provider(), status, strings.Join(e.EnvVars, " "), note)
			}
			return w.Flush()
		},
	}
}
