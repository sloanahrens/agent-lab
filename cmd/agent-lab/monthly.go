package main

import (
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
	"github.com/sloanahrens/agent-lab/internal/eval/runner"
	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

// evalMonthly runs the config's baseline arm (and any --arms) over the frozen
// corpus, records or compares the baseline record, writes the report under
// --results/<date>, and fails unless the run is valid.
func evalMonthly(args []string, d evalDeps) error {
	ctx := context.Background()
	fs := d.flags("monthly")
	cfgPath := fs.String("config", evalcfg.Path(), "eval config file")
	manifest := fs.String("manifest", defaultManifest, "corpus manifest")
	repo := fs.String("repo", "", "repo the cases were selected from")
	resultsRoot := fs.String("results", "", "results root directory")
	baselinePath := fs.String("baseline", "", "baseline record JSON file")
	liveOM := fs.String("live-om", "", "absolute path to the town's om, whose version answers for the live reviewer")
	omSrc := fs.String("om-src", "", "absolute path to the job's om git clone, rebuilt to the live version when the harness om differs")
	armList := fs.String("arms", "", "comma-separated extra arms to run alongside the baseline")
	repeats := fs.Int("repeats", 3, "reviews per case; each reported rate is the mean over repeats")
	rebase := fs.Bool("rebase", false, "record this valid run as the baseline, whether or not one exists (one-off hand run)")
	printPlist := fs.Bool("print-plist", false, "print a launchd plist for the monthly job and exit")
	if err := parseFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		if *printPlist {
			return fmt.Errorf("monthly: --print-plist: %w", err)
		}
		dir := ""
		if filepath.IsAbs(*resultsRoot) {
			dir = filepath.Join(*resultsRoot, d.Now().UTC().Format("2006-01-02"))
		}
		return failMonthly(ctx, d, err.Error(), "unavailable", dir)
	}
	if *printPlist && *rebase {
		return errors.New("monthly: --print-plist and --rebase cannot be combined: --rebase is a one-off hand run")
	}
	date := d.Now().UTC().Format("2006-01-02")
	resultsDir := ""
	if filepath.IsAbs(*resultsRoot) {
		resultsDir = filepath.Join(*resultsRoot, date)
	}
	if *repeats < 1 {
		if *printPlist {
			return fmt.Errorf("monthly: --print-plist: --repeats must be at least 1, got %d", *repeats)
		}
		return failMonthly(ctx, d, fmt.Sprintf("--repeats must be at least 1, got %d", *repeats), "unavailable", resultsDir)
	}
	for _, f := range []struct{ name, v string }{{"repo", *repo}, {"results", *resultsRoot}, {"baseline", *baselinePath}, {"live-om", *liveOM}} {
		if f.v == "" || !filepath.IsAbs(f.v) {
			msg := fmt.Sprintf("--%s must be a required absolute path, got %q", f.name, f.v)
			if *printPlist {
				return fmt.Errorf("monthly: --print-plist: %s", msg)
			}
			return failMonthly(ctx, d, msg, "unavailable", resultsDir)
		}
	}
	if *printPlist {
		if *omSrc != "" && !filepath.IsAbs(*omSrc) {
			return fmt.Errorf("monthly: --print-plist: --om-src must be an absolute path, got %q", *omSrc)
		}
		return monthlyPlist(d, *cfgPath, *manifest, *repo, *resultsRoot, *baselinePath, *liveOM, *omSrc, *armList, *repeats)
	}
	if *omSrc != "" && !filepath.IsAbs(*omSrc) {
		return failMonthly(ctx, d, fmt.Sprintf("--om-src must be an absolute path, got %q", *omSrc), "unavailable", resultsDir)
	}
	cfg, err := evalcfg.Load(*cfgPath)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: "+err.Error(), "unavailable", resultsDir)
	}
	liveVer, err := versionRead(ctx, d, *liveOM)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: live om version: "+err.Error(), "unavailable", resultsDir)
	}
	harnessVer, herr := versionRead(ctx, d, cfg.OmBin)
	if *omSrc != "" && (herr != nil || harnessVer != liveVer) {
		if rerr := rebuildOM(ctx, d, *omSrc, liveVer); rerr != nil {
			return failMonthly(ctx, d, "invalid run: om rebuild: "+rerr.Error(), "unavailable", resultsDir)
		}
		harnessVer, herr = versionRead(ctx, d, cfg.OmBin)
	}
	if herr != nil {
		return failMonthly(ctx, d, "invalid run: harness om version: "+herr.Error(), "unavailable", resultsDir)
	}
	if liveVer != harnessVer {
		return failMonthly(ctx, d, fmt.Sprintf("invalid run: harness om version %q differs from live om version %q", harnessVer, liveVer), "unavailable", resultsDir)
	}
	m, err := corpus.Load(*manifest)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: "+err.Error(), "unavailable", resultsDir)
	}
	all, err := cfg.OmArms(d.Home)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: "+err.Error(), "unavailable", resultsDir)
	}
	list := cfg.Baseline
	if *armList != "" {
		list += "," + *armList
	}
	arms, err := pickArms(all, list)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: "+err.Error(), "unavailable", resultsDir)
	}
	stored, hasBase, err := score.ReadBaseline(*baselinePath)
	if err != nil {
		return failMonthly(ctx, d, "invalid run: baseline: "+err.Error(), "unavailable", resultsDir)
	}
	if hasBase && !*rebase && stored.Arm != cfg.Baseline {
		return failMonthly(ctx, d, fmt.Sprintf("invalid run: baseline %s is for arm %q, config baseline is %q", *baselinePath, stored.Arm, cfg.Baseline), "unavailable", resultsDir)
	}
	if hasBase && !*rebase {
		sr := max(stored.Repeats, 1)
		if sr != *repeats {
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: baseline %s was recorded over %d reviews per case; this run uses %d; re-run with --rebase to record a new baseline", *baselinePath, sr, *repeats), "unavailable", resultsDir)
		}
	}
	if !hasBase && !*rebase {
		return failMonthly(ctx, d, fmt.Sprintf("invalid run: no baseline at %s; run the monthly command once by hand with --rebase to record one", *baselinePath), "unavailable", resultsDir)
	}
	if err := os.MkdirAll(*resultsRoot, 0o755); err != nil {
		return failMonthly(ctx, d, "invalid run: results dir: "+err.Error(), "unavailable", resultsDir)
	}
	scratch, err := os.MkdirTemp(*resultsRoot, ".monthly-scratch-")
	if err != nil {
		return failMonthly(ctx, d, "invalid run: scratch dir: "+err.Error(), "unavailable", resultsDir)
	}
	defer os.RemoveAll(scratch)
	omOpts := omrun.Options{OmBin: cfg.OmBin, Depth: cfg.OmDepth, Threshold: cfg.OmThreshold, Timeout: cfg.OmTimeout(), Now: d.Now}
	o := runner.Options{
		Manifest: m, Arms: arms, ResultsRoot: *resultsRoot, Date: date, Parallel: cfg.Parallel, OmVersion: harnessVer,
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
	// Repeat 1 writes to results/<date>; repeat i from 2 up writes to results/<date>/repeat/<i>.
	runs := make([]runner.Options, *repeats)
	for i := range runs {
		runs[i] = o
		if i > 0 {
			runs[i].ResultsRoot, runs[i].Date = filepath.Join(*resultsRoot, date, "repeat"), strconv.Itoa(i+1)
		}
	}
	now := d.Now()
	// Plan, check and record every repeat before the first review.
	for i, oi := range runs {
		_, record, storedArms, mixed, err := planRun(oi)
		if err != nil {
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: %v; move %s aside and rerun", i+1, err, filepath.Join(oi.ResultsRoot, oi.Date)), "unavailable", resultsDir)
		}
		check := append(append([]omrun.Arm{}, storedArms...), mixed...)
		if err := checkMixed(oi.ResultsRoot, oi.Date, cfg, check, d.Commit, harnessVer, now); err != nil {
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: %v; move %s aside and rerun", i+1, err, filepath.Join(oi.ResultsRoot, oi.Date)), "unavailable", resultsDir)
		}
		if len(record) > 0 {
			if err := recordRun(oi.ResultsRoot, oi.Date, cfg, record, d.Commit, harnessVer, now); err != nil {
				return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: %v; move %s aside and rerun", i+1, err, filepath.Join(oi.ResultsRoot, oi.Date)), "unavailable", resultsDir)
			}
		}
	}
	summary := filepath.Join(*resultsRoot, date, "summary.md")
	lines := []string{fmt.Sprintf("## Monthly rates over %d reviews per case", len(runs)), "", "The tables above are repeat 1 only.", ""}
	var totals score.Rates
	var locatedSum float64
	var locatedN int
	var landingBlocked, landingFalseReject float64
	for i, oi := range runs {
		n := i + 1
		_, runErr := runner.Run(ctx, oi)
		rs, readErr := results.ReadDate(oi.ResultsRoot, oi.Date)
		var sum *score.ArmSummary
		sums, sumErr := score.Summarise(m.Cases, rs, cfg.ToleranceLines)
		for j := range sums {
			if sums[j].Arm == cfg.Baseline {
				sum = &sums[j]
			}
		}
		under := filepath.Join(oi.ResultsRoot, oi.Date)
		var zero []string
		if sum != nil {
			for i, k := range []int{sum.RecallStrict.N, sum.FalseReject.N, sum.SeededBlocked.N} {
				if k == 0 {
					zero = append(zero, []string{"strict recall", "false-reject", "seeded-blocked"}[i])
				}
			}
		}
		switch {
		case readErr != nil && !errors.Is(readErr, os.ErrNotExist):
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: results unreadable: %v", n, readErr), "unavailable", resultsDir)
		case sumErr != nil:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: summarize: repeat %d: %v", n, sumErr), "unavailable", resultsDir)
		case sum == nil && runErr != nil:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: runner failed: %v; baseline arm %q has no results under %s", n, runErr, cfg.Baseline, under), "unavailable", resultsDir)
		case sum == nil:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: baseline arm %q has no results under %s", n, cfg.Baseline, under), "unavailable", resultsDir)
		case runErr != nil:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: runner failed: %v", n, runErr), "unavailable", resultsDir)
		case sum.Missing > 0:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: %d case(s) missing for baseline arm %q", n, sum.Missing, cfg.Baseline), "unavailable", resultsDir)
		case float64(sum.Errors)/float64(len(m.Cases)) > cfg.Bar.MaxTimeoutRate+1e-9:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: %d errors of %d cases (%.3f) exceed max_timeout_rate %.3f", n, sum.Errors, len(m.Cases), float64(sum.Errors)/float64(len(m.Cases)), cfg.Bar.MaxTimeoutRate), "unavailable", resultsDir)
		case len(zero) > 0:
			return failMonthly(ctx, d, fmt.Sprintf("invalid run: repeat %d: rate over zero cases: %s", n, strings.Join(zero, ", ")), "unavailable", resultsDir)
		}
		lines = append(lines, fmt.Sprintf("- repeat %d: strict recall %.3f, false-reject %.3f, seeded-blocked %.3f", n, sum.RecallStrict.P, sum.FalseReject.P, sum.SeededBlocked.P))
		totals.RecallStrict += sum.RecallStrict.P
		totals.FalseReject += sum.FalseReject.P
		totals.SeededBlocked += sum.SeededBlocked.P
		landingBlocked += sum.BlockedAtLanding.P
		landingFalseReject += sum.FalseRejectAtLanding.P
		if r := sum.LocatedInMutatedFunc; r.N > 0 {
			locatedSum += r.P
			locatedN++
		}
	}
	rates := score.Rates{RecallStrict: totals.RecallStrict / float64(len(runs)), FalseReject: totals.FalseReject / float64(len(runs)), SeededBlocked: totals.SeededBlocked / float64(len(runs))}
	ratesS := fmt.Sprintf("strict recall %.3f, false-reject %.3f, seeded-blocked %.3f", rates.RecallStrict, rates.FalseReject, rates.SeededBlocked)
	if err := evalReport([]string{"--config", *cfgPath, "--manifest", *manifest, "--results", *resultsRoot, "--date", date}, d); err != nil {
		return failMonthly(ctx, d, "invalid run: report: "+err.Error(), ratesS, resultsDir)
	}
	// Every step that can fail runs before the baseline write, so a failed run
	// never leaves a new or changed baseline.
	lines = append(lines, fmt.Sprintf("- mean: strict recall %.3f, false-reject %.3f, seeded-blocked %.3f", rates.RecallStrict, rates.FalseReject, rates.SeededBlocked))
	locatedMean := "n/a"
	if locatedN > 0 {
		locatedMean = fmt.Sprintf("%.3f", locatedSum/float64(locatedN))
	}
	lines = append(lines, "- mean located in the mutated function: "+locatedMean)
	lines = append(lines, fmt.Sprintf("- mean at the landing rule: seeded blocked %.3f, false-reject %.3f", landingBlocked/float64(len(runs)), landingFalseReject/float64(len(runs))))
	if err := appendMonthlyLimit(summary, strings.Join(lines, "\n")); err != nil {
		return failMonthly(ctx, d, "invalid run: summary rates: "+err.Error(), ratesS, resultsDir)
	}
	appendLimit := d.AppendLimit
	if appendLimit == nil {
		appendLimit = appendMonthlyLimit
	}
	if err := appendLimit(summary, monthlyLimit); err != nil {
		return failMonthly(ctx, d, "invalid run: summary limit: "+err.Error(), ratesS, resultsDir)
	}
	end := ""
	switch {
	case !hasBase || *rebase:
		rec := score.BaselineRecord{Date: date, Arm: cfg.Baseline, Threshold: cfg.OmThreshold, Repeats: *repeats, Rates: rates}
		if err := score.WriteBaseline(*baselinePath, rec); err != nil {
			return failMonthly(ctx, d, "invalid run: baseline write: "+err.Error(), ratesS, resultsDir)
		}
		end = "; wrote baseline " + *baselinePath + ": it is the baseline"
		if hasBase {
			end = "; rebased baseline " + *baselinePath
		}
	default:
		if drop, reason := score.Drop(stored.Rates, rates); drop {
			return failMonthly(ctx, d, "drop: "+reason, ratesS, resultsDir)
		}
		end = "; baseline " + *baselinePath + " unchanged"
	}
	fmt.Fprintln(d.Stdout, monthlyLimit)
	fmt.Fprintf(d.Stdout, "monthly: strict recall %.3f, false-reject %.3f, seeded-blocked %.3f; results %s%s; om %s\n",
		rates.RecallStrict, rates.FalseReject, rates.SeededBlocked, resultsDir, end, harnessVer)
	return nil
}

// monthlyLimit states how the eval arms' claude launcher differs from the live
// reviewer's; om appends the live read-only tool flags to every claude backend.
const monthlyLimit = "Limit: om adds the live reviewer's read-only tool flags to this arm's claude backend too; only the launcher differs. These reviews ran this machine's claude with its plan login; the live reviewer runs claude through gt daemon claude-exec with a token file."

// appendMonthlyLimit appends limit to summary.md, separated from the report by
// a blank line.
func appendMonthlyLimit(path, limit string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "\n%s\n", limit)
	return errors.Join(werr, f.Close())
}

// monthlyCallTimeout bounds each monthly om version read and the escalation: a
// call that does not return within it is handled as that call failing.
func monthlyCallTimeout(d evalDeps) time.Duration {
	if d.CallTimeout == 0 {
		return 2 * time.Minute
	}
	return d.CallTimeout
}

// versionRead reads the version of the om at bin under monthlyCallTimeout.
func versionRead(ctx context.Context, d evalDeps, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, monthlyCallTimeout(d))
	defer cancel()
	return omrun.OmVersion(ctx, d.X, bin)
}

// failMonthly raises one HIGH escalation for an invalid monthly run and
// returns an error naming reason; a failed escalation is joined to it, and an
// escalation that times out says so, since the job's log is then the only record.
func failMonthly(ctx context.Context, d evalDeps, reason, rates, resultsDir string) error {
	msg := fmt.Sprintf("om eval monthly: %s; rates: %s; results %s", reason, rates, resultsDir)
	var env []string
	if d.env("BD_ACTOR") == "" && d.env("BEADS_ACTOR") == "" {
		env = []string{"BD_ACTOR=agentlab/eval-monthly"}
	}
	ctx, cancel := context.WithTimeout(ctx, monthlyCallTimeout(d))
	defer cancel()
	out, err := d.X.Run(ctx, "", env, "gt", "escalate", msg, "-s", "HIGH")
	failure := fmt.Errorf("monthly: %s", reason)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errors.Join(failure, fmt.Errorf("monthly: escalate timed out after %s: %w", monthlyCallTimeout(d), err))
	case err != nil:
		return errors.Join(failure, fmt.Errorf("monthly: escalate: %w", err))
	case out.Exit != 0:
		tail := strings.TrimSpace(string(out.Stderr))
		if len(tail) > 300 {
			tail = strings.TrimSpace(tail[len(tail)-300:])
		}
		if tail != "" {
			return errors.Join(failure, fmt.Errorf("monthly: escalate exited %d: %s", out.Exit, tail))
		}
		return errors.Join(failure, fmt.Errorf("monthly: escalate exited %d", out.Exit))
	}
	return failure
}

// omVersionSHA matches a full om commit hash: exactly 40 lowercase hex digits,
// refused before it reaches git.
var omVersionSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// rebuildOM fetches liveVer in the om clone at omSrc, checks it out detached,
// and builds om beside agent-lab with that version; errors name the failed step.
// The three steps share one deadline, d.RebuildTimeout or 10 minutes when zero.
func rebuildOM(ctx context.Context, d evalDeps, omSrc, liveVer string) error {
	if !omVersionSHA.MatchString(liveVer) {
		return fmt.Errorf("version %q is not 40 lowercase hex digits", liveVer)
	}
	timeout := d.RebuildTimeout
	if timeout == 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	step := func(name, dir string, args ...string) error {
		out, err := d.X.Run(ctx, dir, nil, args[0], args[1:]...)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if out.Exit != 0 {
			return fmt.Errorf("%s exited %d", name, out.Exit)
		}
		return nil
	}
	if err := step("fetch", omSrc, "git", "fetch", "--quiet", "origin"); err != nil {
		return err
	}
	if err := step("checkout", omSrc, "git", "checkout", "--quiet", "--detach", liveVer); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("build: executable: %w", err)
	}
	return step("build", omSrc, "go", "build", "-ldflags", "-X main.version="+liveVer, "-o", filepath.Join(filepath.Dir(exe), "om"), "./cmd/om")
}

// monthlyPlist prints a launchd plist that runs the monthly command on day 1
// of each month, using the executable path, working directory and environment
// of this invocation. It never includes --rebase: the recurring job compares
// against the recorded baseline.
func monthlyPlist(d evalDeps, cfgPath, manifest, repo, root, baseline, liveOM, omSrc, arms string, repeats int) error {
	home, path := d.env("HOME"), d.env("PATH")
	if home == "" || path == "" {
		return errors.New("monthly: --print-plist requires HOME and PATH in the environment")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("monthly: --print-plist: executable: %w", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("monthly: --print-plist: working directory: %w", err)
	}
	args := []string{exe, "eval", "monthly", "--config", cfgPath, "--manifest", manifest, "--repo", repo, "--results", root, "--baseline", baseline, "--live-om", liveOM, "--repeats", strconv.Itoa(repeats)}
	if omSrc != "" {
		args = append(args, "--om-src", omSrc)
	}
	if arms != "" {
		args = append(args, "--arms", arms)
	}
	esc := func(s string) (string, error) {
		var sb strings.Builder
		if err := xml.EscapeText(&sb, []byte(s)); err != nil {
			return "", fmt.Errorf("monthly: --print-plist: escape: %w", err)
		}
		return sb.String(), nil
	}
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>com.agent-lab.eval-monthly</string>\n\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range args {
		ea, err := esc(a)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", ea)
	}
	b.WriteString("\t</array>\n")
	ewd, err := esc(wd)
	if err != nil {
		return err
	}
	ehome, err := esc(home)
	if err != nil {
		return err
	}
	epath, err := esc(path)
	if err != nil {
		return err
	}
	elog, err := esc(filepath.Join(root, "monthly.log"))
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "\t<key>WorkingDirectory</key>\n\t<string>%s</string>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>HOME</key>\n\t\t<string>%s</string>\n\t\t<key>PATH</key>\n\t\t<string>%s</string>\n\t</dict>\n\t<key>StandardOutPath</key>\n\t<string>%s</string>\n\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n\t<key>StartCalendarInterval</key>\n\t<dict>\n\t\t<key>Day</key>\n\t\t<integer>1</integer>\n\t\t<key>Hour</key>\n\t\t<integer>3</integer>\n\t\t<key>Minute</key>\n\t\t<integer>0</integer>\n\t</dict>\n</dict>\n</plist>\n",
		ewd, ehome, epath, elog, elog)
	_, err = fmt.Fprint(d.Stdout, b.String())
	return err
}
