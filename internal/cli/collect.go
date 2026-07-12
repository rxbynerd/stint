package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/rxbynerd/stint/internal/collect"
	"github.com/rxbynerd/stint/internal/collector"
	"github.com/rxbynerd/stint/internal/config"
	"github.com/rxbynerd/stint/internal/store"
	"github.com/rxbynerd/stint/internal/types"
)

type collectFlags struct {
	date      string
	since     string
	until     string
	providers []string
	output    string
	strict    bool
	format    string
	timeout   time.Duration
	replace   bool
}

func (a *App) collectCmd() *cobra.Command {
	var flags collectFlags
	cmd := &cobra.Command{
		Use:   "collect",
		Short: "Collect one or more UTC days of usage and spend into day files",
		Long:  "Collect token usage and spend for one or more UTC days and write\none JSON day file per day (merging by provider unless --replace).\n\n" + exitCodeHelp,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runCollect(cmd, flags)
		},
	}
	cmd.Flags().StringVar(&flags.date, "date", "", "UTC day to collect (YYYY-MM-DD; default: yesterday)")
	cmd.Flags().StringVar(&flags.since, "since", "", "backfill range start, inclusive (YYYY-MM-DD)")
	cmd.Flags().StringVar(&flags.until, "until", "", "backfill range end, inclusive (default: yesterday)")
	cmd.Flags().StringSliceVar(&flags.providers, "providers", nil, "comma-separated provider subset (default: all with credentials)")
	cmd.Flags().StringVar(&flags.output, "output", "", "output directory (default: $STINT_DATA_DIR or ./data)")
	cmd.Flags().BoolVar(&flags.strict, "strict", false, "fail pre-flight if any selected provider is missing credentials")
	cmd.Flags().StringVar(&flags.format, "format", "summary", "output format: summary (stderr) or json (day reports on stdout)")
	cmd.Flags().DurationVar(&flags.timeout, "timeout", 5*time.Minute, "per-provider collection deadline")
	cmd.Flags().BoolVar(&flags.replace, "replace", false, "rewrite day files instead of merging by provider")
	return cmd
}

func (a *App) runCollect(cmd *cobra.Command, flags collectFlags) error {
	if flags.format != "summary" && flags.format != "json" {
		return &ExitError{Code: ExitUsage, Err: fmt.Errorf("unknown --format %q (want summary or json)", flags.format)}
	}

	cfg, err := a.loadConfig()
	if err != nil {
		return err
	}

	days, err := a.resolveDays(flags)
	if err != nil {
		return err
	}

	selected, err := a.selectCollectors(cfg, flags)
	if err != nil {
		return err
	}

	outputDir := flags.output
	if outputDir == "" {
		outputDir = cfg.DataDir
	}
	if outputDir == "" {
		outputDir = "data"
	}

	worst := ExitOK
	for _, day := range days {
		outcomes := collect.Run(cmd.Context(), selected, day, flags.timeout, a.Now)

		report := types.DayReport{
			SchemaVersion: types.SchemaVersion,
			Date:          day,
			GeneratedAt:   a.Now().UTC(),
			Stint:         types.ToolInfo{Name: "stint", Version: Version},
			Providers:     collect.ProviderResults(outcomes),
			Records:       collect.Records(outcomes),
		}

		path, err := store.Write(outputDir, report, flags.replace)
		if err != nil {
			return &ExitError{Code: ExitUsage, Err: fmt.Errorf("write day file: %w", err)}
		}

		a.printSummary(day, outcomes, path)
		if flags.format == "json" {
			// One report per line for ranges; a single day is plain JSON.
			enc := json.NewEncoder(cmd.OutOrStdout())
			if err := enc.Encode(report); err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
		}

		if code := dayExitCode(outcomes); code > worst {
			worst = code
		}
	}

	if worst != ExitOK {
		return &ExitError{Code: worst, Err: fmt.Errorf("collection incomplete (see day file provider statuses)")}
	}
	return nil
}

// resolveDays turns the date flags into the list of days to collect.
func (a *App) resolveDays(flags collectFlags) ([]types.Day, error) {
	usage := func(format string, args ...any) error {
		return &ExitError{Code: ExitUsage, Err: fmt.Errorf(format, args...)}
	}
	yesterday := types.DayOf(a.Now().UTC().AddDate(0, 0, -1))
	today := types.DayOf(a.Now())

	if flags.date != "" && (flags.since != "" || flags.until != "") {
		return nil, usage("--date cannot be combined with --since/--until")
	}

	if flags.since == "" && flags.until != "" {
		return nil, usage("--until requires --since")
	}

	if flags.since != "" {
		start, err := types.ParseDay(flags.since)
		if err != nil {
			return nil, usage("--since: %v", err)
		}
		end := yesterday
		if flags.until != "" {
			if end, err = types.ParseDay(flags.until); err != nil {
				return nil, usage("--until: %v", err)
			}
		}
		if string(end) < string(start) {
			return nil, usage("--until %s is before --since %s", end, start)
		}
		var days []types.Day
		for d := start; string(d) <= string(end); d = d.Next() {
			days = append(days, d)
		}
		if len(days) > 92 {
			return nil, usage("range %s..%s is %d days; cap is 92 (collect in batches)", start, end, len(days))
		}
		a.warnIfIncomplete(days, today)
		return days, nil
	}

	day := yesterday
	if flags.date != "" {
		var err error
		if day, err = types.ParseDay(flags.date); err != nil {
			return nil, usage("--date: %v", err)
		}
	}
	a.warnIfIncomplete([]types.Day{day}, today)
	return []types.Day{day}, nil
}

func (a *App) warnIfIncomplete(days []types.Day, today types.Day) {
	for _, d := range days {
		if string(d) >= string(today) {
			fmt.Fprintf(a.Stderr, "stint: warning: %s is not a complete UTC day yet; figures will be partial\n", d)
		}
	}
}

// selectCollectors applies --providers and the pre-flight rules:
// explicitly named providers must be available, and --strict extends
// that to every selected provider. Both block before any network call.
func (a *App) selectCollectors(cfg *config.Config, flags collectFlags) ([]collector.Collector, error) {
	entries := a.Registry(cfg)
	if len(entries) == 0 {
		return nil, &ExitError{Code: ExitUsage, Err: fmt.Errorf("no providers registered in this build")}
	}

	byName := map[types.Provider]collector.Collector{}
	var all []collector.Collector
	for _, e := range entries {
		byName[e.Collector.Provider()] = e.Collector
		all = append(all, e.Collector)
	}

	selected := all
	explicit := false
	if len(flags.providers) > 0 {
		explicit = true
		selected = nil
		for _, name := range flags.providers {
			c, ok := byName[types.Provider(name)]
			if !ok {
				known := make([]string, 0, len(all))
				for _, e := range entries {
					known = append(known, string(e.Collector.Provider()))
				}
				return nil, &ExitError{Code: ExitUsage, Err: fmt.Errorf("unknown provider %q (known: %s)", name, strings.Join(known, ", "))}
			}
			selected = append(selected, c)
		}
	}

	if explicit || flags.strict {
		for _, c := range selected {
			if ok, reason := c.Available(); !ok {
				return nil, &ExitError{Code: ExitBlocked, Err: fmt.Errorf("%s: %s", c.Provider(), reason)}
			}
		}
	}
	return selected, nil
}

// dayExitCode maps one day's outcomes onto the contract: any failure
// alongside success is partial; nothing but failures is no-data.
func dayExitCode(outcomes []collect.Outcome) int {
	attempted, failed := 0, 0
	partial := false
	for _, o := range outcomes {
		switch o.Status {
		case types.StatusOK:
			attempted++
		case types.StatusPartial:
			attempted++
			partial = true
		case types.StatusError:
			attempted++
			failed++
		}
	}
	switch {
	case attempted > 0 && failed == attempted:
		return ExitNoData
	case failed > 0 || partial:
		return ExitPartial
	default:
		return ExitOK
	}
}

func (a *App) printSummary(day types.Day, outcomes []collect.Outcome, path string) {
	var totalNative, totalEstimated float64
	for _, o := range outcomes {
		line := fmt.Sprintf("%s  %-12s %-12s %d records", day, o.Provider, o.Status, len(o.Result.Records))
		if o.Reason != "" {
			line += "  (" + o.Reason + ")"
		}
		fmt.Fprintln(a.Stderr, line)
		for _, w := range o.Result.Warnings {
			fmt.Fprintf(a.Stderr, "%s  %-12s warning: %s\n", day, o.Provider, w)
		}
		for _, r := range o.Result.Records {
			if r.Cost == nil {
				continue
			}
			switch r.Cost.Source {
			case types.CostNative:
				totalNative += r.Cost.Amount
			case types.CostEstimated, types.CostReconciled:
				totalEstimated += r.Cost.Amount
			}
		}
	}
	fmt.Fprintf(a.Stderr, "%s  total: $%.4f native, $%.4f estimated -> %s\n", day, totalNative, totalEstimated, path)
}
