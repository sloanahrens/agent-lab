package main

import (
	"fmt"
	"slices"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// recordRun writes the given arms' run.json entries under root/date by joining
// runArms and results.WriteRun, wrapping either error with "run record:".
func recordRun(root, date string, cfg evalcfg.Config, arms []omrun.Arm, commit, omVersion string, started time.Time) error {
	entries, err := runArms(cfg, arms, commit, omVersion, started)
	if err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	if err := results.WriteRun(root, date, entries); err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	return nil
}

// runArms builds the run.json entry of each selected arm, in the order given.
// The model comes from the matching cfg.Arms entry; the backend is the one
// already expanded for om. An arm with no config entry, and an entry that fails
// results.RunArm.Validate, are errors naming the arm.
func runArms(cfg evalcfg.Config, arms []omrun.Arm, commit, omVersion string, started time.Time) ([]results.RunArm, error) {
	byName := make(map[string]evalcfg.ArmConfig, len(cfg.Arms))
	for _, a := range cfg.Arms {
		byName[a.Name] = a
	}
	startedUTC := started.UTC().Format(time.RFC3339)
	out := make([]results.RunArm, 0, len(arms))
	for _, a := range arms {
		c, ok := byName[a.Name]
		if !ok {
			return nil, fmt.Errorf("run.json: arm %q is not in the eval config", a.Name)
		}
		ra := results.RunArm{
			Name:          a.Name,
			Model:         c.Model,
			Backend:       slices.Clone(a.Backend),
			HarnessCommit: commit,
			OmVersion:     omVersion,
			Started:       startedUTC,
		}
		if err := ra.Validate(); err != nil {
			return nil, fmt.Errorf("run.json: arm %q: %w", a.Name, err)
		}
		out = append(out, ra)
	}
	return out, nil
}
