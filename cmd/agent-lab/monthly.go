package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
	"github.com/sloanahrens/agent-lab/internal/eval/runner"
	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

// evalMonthly runs the config's baseline arm over the frozen corpus, writes
// the report under --results/<date>, and fails unless the run is valid.
func evalMonthly(args []string, d evalDeps) error {
	fs := d.flags("monthly")
	cfgPath := fs.String("config", evalcfg.Path(), "eval config file")
	manifest := fs.String("manifest", defaultManifest, "corpus manifest")
	repo := fs.String("repo", "", "repo the cases were selected from")
	resultsRoot := fs.String("results", "", "results root directory")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	for _, f := range []struct{ name, v string }{{"repo", *repo}, {"results", *resultsRoot}} {
		if f.v == "" || !filepath.IsAbs(f.v) {
			return fmt.Errorf("--%s must be a required absolute path, got %q", f.name, f.v)
		}
	}
	cfg, err := evalcfg.Load(*cfgPath)
	if err != nil {
		return err
	}
	m, err := corpus.Load(*manifest)
	if err != nil {
		return err
	}
	all, err := cfg.OmArms(d.Home)
	if err != nil {
		return err
	}
	arms, err := pickArms(all, cfg.Baseline)
	if err != nil {
		return err
	}
	date := d.Now().UTC().Format("2006-01-02")
	resultsDir := filepath.Join(*resultsRoot, date)
	if err := os.MkdirAll(*resultsRoot, 0o755); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(*resultsRoot, ".monthly-scratch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	omOpts := omrun.Options{OmBin: cfg.OmBin, Depth: cfg.OmDepth, Threshold: cfg.OmThreshold, Timeout: cfg.OmTimeout(), Now: d.Now}
	o := runner.Options{
		Manifest: m, Arms: arms, ResultsRoot: *resultsRoot, Date: date, Parallel: cfg.Parallel,
		Materialize: func(ctx context.Context, c corpus.Case) (string, func() error, error) {
			return corpus.Materialize(ctx, d.X, *repo, scratch, c)
		},
		Review: func(ctx context.Context, c corpus.Case, a omrun.Arm, checkout string) (results.Result, error) {
			home, err := os.MkdirTemp(scratch, "om-")
			if err != nil {
				return results.Result{}, err
			}
			defer os.RemoveAll(home)
			oo := omOpts
			oo.ConfigHome = home
			return omrun.Review(ctx, d.X, c, a, checkout, oo)
		},
	}
	_, runErr := runner.Run(context.Background(), o)
	rs, readErr := results.ReadDate(*resultsRoot, date)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("monthly: results unreadable: %w", readErr)
	}
	var sum *score.ArmSummary
	if readErr == nil {
		sums, err := score.Summarise(m.Cases, rs, cfg.ToleranceLines)
		if err != nil {
			return fmt.Errorf("monthly: summarize: %w", err)
		}
		for i := range sums {
			if sums[i].Arm == cfg.Baseline {
				sum = &sums[i]
			}
		}
	}
	if sum == nil {
		if runErr != nil {
			return fmt.Errorf("monthly: runner failed: %w; baseline arm %q has no results under %s", runErr, cfg.Baseline, resultsDir)
		}
		return fmt.Errorf("monthly: baseline arm %q has no results under %s", cfg.Baseline, resultsDir)
	}
	if runErr != nil {
		return fmt.Errorf("monthly: runner failed: %w", runErr)
	}
	if sum.Missing > 0 {
		return fmt.Errorf("monthly: %d case(s) missing for baseline arm %q", sum.Missing, cfg.Baseline)
	}
	if rate := float64(sum.Errors) / float64(len(m.Cases)); rate > cfg.Bar.MaxTimeoutRate+1e-9 {
		return fmt.Errorf("monthly: %d errors of %d cases (%.3f) exceed max_timeout_rate %.3f", sum.Errors, len(m.Cases), rate, cfg.Bar.MaxTimeoutRate)
	}
	var zero []string
	if sum.RecallStrict.N == 0 {
		zero = append(zero, "strict recall")
	}
	if sum.FalseReject.N == 0 {
		zero = append(zero, "false-reject")
	}
	if sum.SeededBlocked.N == 0 {
		zero = append(zero, "seeded-blocked")
	}
	if len(zero) > 0 {
		return fmt.Errorf("monthly: rate over zero cases: %s", strings.Join(zero, ", "))
	}
	if err := evalReport([]string{"--config", *cfgPath, "--manifest", *manifest, "--results", *resultsRoot, "--date", date}, d); err != nil {
		return fmt.Errorf("monthly: report: %w", err)
	}
	fmt.Fprintf(d.Stdout, "monthly: strict recall %.3f, false-reject %.3f, seeded-blocked %.3f; results %s\n",
		sum.RecallStrict.P, sum.FalseReject.P, sum.SeededBlocked.P, resultsDir)
	return nil
}
