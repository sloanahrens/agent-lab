// Package omrun runs one `om review` for the eval and turns its outcome into a
// results.Result.
//
// Facts about om, read from its source (origin/main, internal/cli/cli.go,
// internal/config/config.go, internal/verdict/verdict.go):
//   - `om review` takes -C <dir>, exactly one of --base/--branch/--stdin
//     (--head only with --base, default HEAD), --depth, --threshold, --timeout
//     (WHOLE SECONDS, an integer string), --out <file> (default: stdout) and
//     --backend, repeatable, ONE argv ELEMENT PER FLAG.
//   - Exit codes: 0 approve, 1 request_changes, 2 execution/config/usage error.
//   - The JSON verdict goes to stdout: {score, verdict, summary, findings[
//     {id, severity, path, line?, title, detail}], prior_findings?}; verdict is
//     "approve" or "request_changes", derived by om from score and threshold.
//   - The user config is $XDG_CONFIG_HOME/om/config.json when XDG_CONFIG_HOME
//     is set (on every OS, macOS included), else ~/.config/om/config.json. The
//     live file supplies backend, threshold, depth and timeout (and may supply
//     history_man enrichment). Flags override it, but only for keys passed, so
//     Review passes all of them and also points XDG_CONFIG_HOME at an empty
//     dir; HOME is left alone because backend wrappers need the real one.
//   - Version: `om version` prints "om version <v>".
package omrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// timeoutSlack is how long past om's own --timeout the process may live
// before the harness kills it.
const timeoutSlack = 30 * time.Second

// stderrTail is how many trailing bytes of stderr an error result keeps.
const stderrTail = 300

// Arm is one reviewer configuration under test. Backend is the reviewer
// command, already ~-expanded by the caller.
type Arm struct {
	Name    string
	Backend []string
}

// Options are the settings every review in a run shares. ConfigHome must be an
// empty directory the caller made; it becomes XDG_CONFIG_HOME so the live om
// user config cannot influence the eval.
type Options struct {
	OmBin      string
	Timeout    time.Duration
	Depth      string
	Threshold  float64
	ConfigHome string
	Now        func() time.Time
}

func (o Options) validate(c corpus.Case, a Arm, checkout string) error {
	switch {
	case checkout == "":
		return errors.New("omrun: empty checkout")
	case o.OmBin == "":
		return errors.New("omrun: empty om binary")
	case !results.SafeName(a.Name):
		return fmt.Errorf("omrun: unsafe arm name %q", a.Name)
	case len(a.Backend) == 0:
		return fmt.Errorf("omrun: arm %q has no backend", a.Name)
	case o.Timeout < time.Second:
		return errors.New("omrun: timeout must be at least one second")
	case o.ConfigHome == "":
		return errors.New("omrun: empty config home")
	case c.Base == "":
		return fmt.Errorf("omrun: case %q has no base", c.ID)
	}
	for _, e := range a.Backend {
		if e == "" {
			return fmt.Errorf("omrun: arm %q has an empty backend element", a.Name)
		}
	}
	return nil
}

// Review runs om on c in checkout (already at the commit to review, so --head
// is HEAD) and records the outcome. om failures, timeouts and unparseable
// output are returned as Status "error" results; the Go error is only for
// invalid inputs. OmVersion is left for the caller to fill.
func Review(ctx context.Context, x execx.Exec, c corpus.Case, a Arm, checkout string, o Options) (results.Result, error) {
	if err := o.validate(c, a, checkout); err != nil {
		return results.Result{}, err
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	sha, err := RubricSHA(checkout)
	if err != nil {
		return results.Result{}, err
	}
	args := []string{"review", "-C", checkout, "--base", c.Base, "--head", "HEAD",
		"--threshold", strconv.FormatFloat(o.Threshold, 'f', -1, 64),
		"--depth", o.Depth,
		"--timeout", strconv.Itoa(int(o.Timeout / time.Second))}
	for _, e := range a.Backend {
		args = append(args, "--backend", e)
	}

	res := results.Result{CaseID: c.ID, Arm: a.Name, RubricSHA256: sha}
	start := now()
	res.RunStarted = start.UTC().Format(time.RFC3339)

	rctx, cancel := context.WithTimeout(ctx, o.Timeout+timeoutSlack)
	defer cancel()
	out, runErr := x.Run(rctx, checkout, []string{"XDG_CONFIG_HOME=" + o.ConfigHome}, o.OmBin, args...)
	res.WallMS = now().Sub(start).Milliseconds()

	fail := func(msg string) (results.Result, error) {
		res.Status = results.StatusError
		res.Err = msg
		return res, nil
	}
	tail := func() string {
		s := strings.TrimSpace(string(out.Stderr))
		if len(s) > stderrTail {
			s = s[len(s)-stderrTail:]
		}
		if s == "" {
			return ""
		}
		return ": " + s
	}
	switch {
	case errors.Is(runErr, context.DeadlineExceeded):
		return fail("om timed out" + tail())
	case runErr != nil:
		return fail("om did not run: " + runErr.Error() + tail())
	case out.Exit != 0 && out.Exit != 1:
		return fail(fmt.Sprintf("om exit %d%s", out.Exit, tail()))
	}
	v, perr := ParseVerdict(out.Stdout)
	if perr != nil {
		return fail(perr.Error() + tail())
	}
	res.Status = results.StatusOK
	res.Verdict = v
	return res, nil
}

// OmVersion returns om's version string from `om version`.
func OmVersion(ctx context.Context, x execx.Exec, omBin string) (string, error) {
	if omBin == "" {
		return "", errors.New("omrun: empty om binary")
	}
	out, err := x.Run(ctx, "", nil, omBin, "version")
	if err != nil {
		return "", fmt.Errorf("omrun: om version: %w", err)
	}
	if out.Exit != 0 {
		return "", fmt.Errorf("omrun: om version exited %d", out.Exit)
	}
	v, ok := strings.CutPrefix(strings.TrimSpace(string(out.Stdout)), "om version")
	v = strings.TrimSpace(v)
	if !ok || v == "" {
		return "", fmt.Errorf("omrun: unexpected om version output %q", strings.TrimSpace(string(out.Stdout)))
	}
	return v, nil
}

// RubricSHA is the hex sha256 of <checkout>/.om.json, or "none" if the repo has
// no such file.
func RubricSHA(checkout string) (string, error) {
	if checkout == "" {
		return "", errors.New("omrun: empty checkout")
	}
	b, err := os.ReadFile(filepath.Join(checkout, ".om.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "none", nil
	}
	if err != nil {
		return "", fmt.Errorf("omrun: rubric: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
