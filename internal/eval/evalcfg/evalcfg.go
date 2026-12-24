// Package evalcfg loads the om-review eval's JSON config: the arms to compare,
// the decision bar, and the sizes and timeouts of a run.
package evalcfg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

// DefaultPath is where the shipped config lives, relative to the repo root.
const DefaultPath = "config/eval.json"

// Path is $AGENT_LAB_EVAL_CONFIG when set, else DefaultPath.
func Path() string {
	if p := os.Getenv("AGENT_LAB_EVAL_CONFIG"); p != "" {
		return p
	}
	return DefaultPath
}

// ArmConfig names a review backend command. A leading "~/" in any element is
// expanded by OmArms. Model is the arm's declared model id; it is a label the
// eval does not execute.
type ArmConfig struct {
	Name    string   `json:"name"`
	Model   string   `json:"model"`
	Backend []string `json:"backend"`
}

// BarConfig is the decision bar, fixed before the eval runs.
type BarConfig struct {
	RecallMargin       float64 `json:"recall_margin"`
	FalseRejectMargin  float64 `json:"false_reject_margin"`
	StayRecallGap      float64 `json:"stay_recall_gap"`
	StayFalseRejectGap float64 `json:"stay_false_reject_gap"`
	MaxTimeoutRate     float64 `json:"max_timeout_rate"`
}

// Config is the strict-decoded contents of config/eval.json.
type Config struct {
	Arms             []ArmConfig `json:"arms"`
	Baseline         string      `json:"baseline"`
	ToleranceLines   int         `json:"tolerance_lines"`
	Bar              BarConfig   `json:"bar"`
	Parallel         int         `json:"parallel"`
	OmBin            string      `json:"om_bin"`
	OmDepth          string      `json:"om_depth"`
	OmThreshold      float64     `json:"om_threshold"`
	OmTimeoutSec     int         `json:"om_timeout_sec"`
	VerifyTimeoutSec int         `json:"verify_timeout_sec"`
	VerifyCmd        []string    `json:"verify_cmd"`
	VerifyLogDir     string      `json:"verify_log_dir"`
	Seeded           int         `json:"seeded"`
	MaxPerOp         int         `json:"max_per_op"`
	Spare            int         `json:"spare"`
	SkipOps          []string    `json:"skip_ops"`
	Unmodified       int         `json:"unmodified"`
	MinGoAdded       int         `json:"min_go_added"`
	MinLandedAt      string      `json:"min_landed_at"`
	Seed             int64       `json:"seed"`
}

// Load strictly decodes and validates a config file.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("eval config %s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Config{}, fmt.Errorf("eval config %s: unexpected data after the config object", path)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("eval config %s: %w", path, err)
	}
	return c, nil
}

func unit(x float64) bool { return x >= 0 && x <= 1 } // false for NaN

// Validate rejects a config the eval could not run or interpret: arms that are
// missing, duplicated, unsafe as file names, without a model or without a
// command; a baseline that is empty or names no configured arm; a bar that is
// out of range or whose recommend margins exceed its stay gaps; non-positive
// sizes, timeouts or parallelism; a max_per_op outside [0, seeded]; a negative
// spare; and a min_landed_at that is neither empty nor RFC 3339.
func (c Config) Validate() error {
	if len(c.Arms) == 0 {
		return fmt.Errorf("arms must not be empty")
	}
	seen := map[string]bool{}
	for i, a := range c.Arms {
		if !results.SafeName(a.Name) {
			return fmt.Errorf("arms[%d]: name %q is not a safe name", i, a.Name)
		}
		if seen[a.Name] {
			return fmt.Errorf("arms[%d]: duplicate name %q", i, a.Name)
		}
		seen[a.Name] = true
		if len(a.Backend) == 0 {
			return fmt.Errorf("arm %q: backend must not be empty", a.Name)
		}
		for j, e := range a.Backend {
			if e == "" {
				return fmt.Errorf("arm %q: backend[%d] is empty", a.Name, j)
			}
		}
		if a.Model == "" {
			return fmt.Errorf("arm %q: model must not be empty", a.Name)
		}
	}
	if c.Baseline == "" {
		return fmt.Errorf("baseline must not be empty")
	}
	if !seen[c.Baseline] {
		return fmt.Errorf("baseline %q names no configured arm", c.Baseline)
	}
	if c.ToleranceLines < 0 {
		return fmt.Errorf("tolerance_lines must be >= 0, got %d", c.ToleranceLines)
	}
	b := c.Bar
	if !unit(b.RecallMargin) || !unit(b.FalseRejectMargin) || !unit(b.StayRecallGap) || !unit(b.StayFalseRejectGap) || !unit(b.MaxTimeoutRate) {
		return fmt.Errorf("bar values must be in [0,1], got %+v", b)
	}
	if b.RecallMargin > b.StayRecallGap {
		return fmt.Errorf("bar: recall_margin %v exceeds stay_recall_gap %v", b.RecallMargin, b.StayRecallGap)
	}
	if b.FalseRejectMargin > b.StayFalseRejectGap {
		return fmt.Errorf("bar: false_reject_margin %v exceeds stay_false_reject_gap %v", b.FalseRejectMargin, b.StayFalseRejectGap)
	}
	if c.Parallel < 1 {
		return fmt.Errorf("parallel must be >= 1, got %d", c.Parallel)
	}
	if c.OmBin == "" {
		return fmt.Errorf("om_bin must not be empty")
	}
	switch c.OmDepth {
	case "quick", "standard", "deep":
	default:
		return fmt.Errorf("om_depth must be quick, standard or deep, got %q", c.OmDepth)
	}
	if !(c.OmThreshold > 0 && c.OmThreshold <= 1) {
		return fmt.Errorf("om_threshold must be in (0,1], got %v", c.OmThreshold)
	}
	if c.OmTimeoutSec < 1 || c.VerifyTimeoutSec < 1 {
		return fmt.Errorf("om_timeout_sec and verify_timeout_sec must be >= 1")
	}
	if len(c.VerifyCmd) == 0 {
		return fmt.Errorf("verify_cmd must not be empty")
	}
	for j, e := range c.VerifyCmd {
		if e == "" {
			return fmt.Errorf("verify_cmd[%d] is empty", j)
		}
	}
	if c.Seeded < 1 || c.Unmodified < 1 || c.MinGoAdded < 1 {
		return fmt.Errorf("seeded, unmodified and min_go_added must be >= 1")
	}
	if c.MaxPerOp < 0 {
		return fmt.Errorf("max_per_op must be >= 0, got %d", c.MaxPerOp)
	}
	if c.MaxPerOp > c.Seeded {
		return fmt.Errorf("max_per_op %d exceeds seeded %d", c.MaxPerOp, c.Seeded)
	}
	if c.Spare < 0 {
		return fmt.Errorf("spare must be >= 0, got %d", c.Spare)
	}
	if err := c.validateSkipOps(); err != nil {
		return err
	}
	if c.MinLandedAt != "" {
		if _, err := time.Parse(time.RFC3339, c.MinLandedAt); err != nil {
			return fmt.Errorf("min_landed_at must be empty or an RFC 3339 time, got %q: %v", c.MinLandedAt, err)
		}
	}
	return nil
}

// mutationOps are the operation names skip_ops may list; validateSkipOps
// refuses an unknown or duplicate op and a list naming all four.
var mutationOps = []mutate.Op{mutate.InvertCond, mutate.DropErrCheck, mutate.OffByOne, mutate.DropAssert}

func (c Config) validateSkipOps() error {
	for i, name := range c.SkipOps {
		if !slices.Contains(mutationOps, mutate.Op(name)) {
			return fmt.Errorf("skip_ops[%d]: %s is not a mutation operation", i, name)
		}
		if slices.Contains(c.SkipOps[:i], name) {
			return fmt.Errorf("skip_ops[%d]: %s is listed twice", i, name)
		}
	}
	if len(c.SkipOps) == len(mutationOps) { // no duplicates survive the loop
		return fmt.Errorf("skip_ops names every operation, so no mutant could be tried")
	}
	return nil
}

// OmArms returns the arms with a leading "~/" (or a bare "~") in every backend
// element expanded to home. The config is not modified.
func (c Config) OmArms(home string) ([]omrun.Arm, error) {
	if home == "" {
		return nil, fmt.Errorf("home directory is empty; cannot expand ~ in arm backends")
	}
	arms := make([]omrun.Arm, len(c.Arms))
	for i, a := range c.Arms {
		be := make([]string, len(a.Backend))
		for j, e := range a.Backend {
			switch {
			case e == "~":
				be[j] = home
			case strings.HasPrefix(e, "~/"):
				be[j] = filepath.Join(home, e[2:])
			default:
				be[j] = e
			}
		}
		arms[i] = omrun.Arm{Name: a.Name, Backend: be}
	}
	return arms, nil
}

// ScoreBar is the decision bar in the scorer's type.
func (c Config) ScoreBar() score.Bar {
	return score.Bar{
		RecallMargin:       c.Bar.RecallMargin,
		FalseRejectMargin:  c.Bar.FalseRejectMargin,
		StayRecallGap:      c.Bar.StayRecallGap,
		StayFalseRejectGap: c.Bar.StayFalseRejectGap,
		MaxTimeoutRate:     c.Bar.MaxTimeoutRate,
	}
}

// OmTimeout bounds one om review.
func (c Config) OmTimeout() time.Duration { return time.Duration(c.OmTimeoutSec) * time.Second }

// VerifyTimeout bounds one verification run of a mutated case.
func (c Config) VerifyTimeout() time.Duration { return time.Duration(c.VerifyTimeoutSec) * time.Second }
