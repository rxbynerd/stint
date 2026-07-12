// Package store owns the day files: path convention, atomic writes,
// and merge-by-provider semantics. One file per UTC day at
// <dir>/<YYYY>/<YYYY-MM-DD>.json.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rxbynerd/stint/internal/types"
)

// Path returns the day file location under dir.
func Path(dir string, day types.Day) string {
	year, _, _ := strings.Cut(string(day), "-")
	return filepath.Join(dir, year, string(day)+".json")
}

// Load reads a day file. A missing file returns fs.ErrNotExist.
func Load(path string) (*types.DayReport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var report types.DayReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &report, nil
}

// Write persists report for its day under dir, atomically.
//
// Default behaviour is merge-by-provider: when the day file already
// exists, the providers collected in report replace their previous
// entries and records, and every other provider's data is retained.
// This makes re-runs idempotent, lets a provider be backfilled once its
// credential arrives, and lets the telemetry-shaped collectors be
// re-collected after their native cost feeds settle. With replace set,
// the file is rewritten wholesale.
//
// Merging into a file with a different schema_version is refused;
// rewrite those files with replace.
func Write(dir string, report types.DayReport, replace bool) (string, error) {
	path := Path(dir, report.Date)

	if !replace {
		existing, err := Load(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// First write of the day: nothing to merge.
		case err != nil:
			return "", err
		default:
			merged, err := merge(*existing, report)
			if err != nil {
				return "", err
			}
			report = merged
		}
	}

	normalise(&report)

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+string(report.Date)+".*.tmp")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// merge folds update into existing: providers present in update win,
// everything else is retained from existing.
func merge(existing, update types.DayReport) (types.DayReport, error) {
	if existing.SchemaVersion != update.SchemaVersion {
		return types.DayReport{}, fmt.Errorf(
			"day file %s has schema_version %q but this stint writes %q; re-run with --replace to rewrite it",
			existing.Date, existing.SchemaVersion, update.SchemaVersion)
	}
	if existing.Date != update.Date {
		return types.DayReport{}, fmt.Errorf("day file date %q does not match report date %q", existing.Date, update.Date)
	}

	updated := map[types.Provider]bool{}
	for _, pr := range update.Providers {
		updated[pr.Provider] = true
	}

	merged := update // new metadata (generated_at, stint version) wins
	merged.Providers = slices.Clone(update.Providers)
	merged.Records = slices.Clone(update.Records)
	for _, pr := range existing.Providers {
		if !updated[pr.Provider] {
			merged.Providers = append(merged.Providers, pr)
		}
	}
	for _, rec := range existing.Records {
		if !updated[rec.Provider] {
			merged.Records = append(merged.Records, rec)
		}
	}
	return merged, nil
}

// normalise gives the file a deterministic order: providers sorted by
// name, records grouped by provider in that order with each provider's
// records kept in collection order. Deterministic files diff cleanly.
func normalise(report *types.DayReport) {
	slices.SortStableFunc(report.Providers, func(a, b types.ProviderResult) int {
		return strings.Compare(string(a.Provider), string(b.Provider))
	})
	slices.SortStableFunc(report.Records, func(a, b types.UsageRecord) int {
		return strings.Compare(string(a.Provider), string(b.Provider))
	})
}
