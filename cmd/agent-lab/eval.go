package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
	"github.com/sloanahrens/agent-lab/internal/eval/runner"
	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

const (
	evalUsage = "usage: agent-lab eval om-review corpus|run|report|jobcheck [flags]\n       agent-lab eval monthly [flags]"

	defaultManifest = "eval/corpus/om-review/manifest.json"
	defaultResults  = "eval/results/om-review"
)

// evalDeps are the side effects the eval subcommands use, injected so tests
// run no real process and touch no real environment.
type evalDeps struct {
	X              execx.Exec
	VerifyX        execx.Exec                   // runs the corpus verify command; nil means X
	Remove         func(string) error           // removes the corpus progress file; nil means os.Remove
	ReadFile       func(string) ([]byte, error) // reads a manifest; nil means os.ReadFile
	ProbeDir       func(string) error           // probes the verify log dir; nil means probeVerifyLogDir
	AppendLimit    func(string, string) error   // appends the monthly limit to summary.md; nil means appendMonthlyLimit
	RebuildTimeout time.Duration                // bounds the monthly om rebuild's three steps; zero means 10 minutes
	CallTimeout    time.Duration                // bounds each monthly om version read and the escalation; zero means 2 minutes
	Now            func() time.Time
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Home           string // user home for ~ expansion in arm backends
	Commit         string // harness commit the binary was built from
}

// runEval dispatches `eval om-review <sub>`. It returns 0 on success (a run
// whose reviews errored is a success: errors are data) and 2 on a usage,
// system or harness error.
func runEval(args []string, d evalDeps) int {
	if len(args) > 0 && args[0] == "monthly" {
		err := evalMonthly(args[1:], d)
		if err == nil || errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.Stderr, "agent-lab:", err)
		return 2
	}
	if len(args) < 2 || args[0] != "om-review" {
		fmt.Fprintln(d.Stderr, evalUsage)
		return 2
	}
	var err error
	switch args[1] {
	case "corpus":
		err = evalCorpus(args[2:], d)
	case "run":
		err = evalRun(args[2:], d)
	case "report":
		err = evalReport(args[2:], d)
	case "jobcheck":
		err = evalJobCheck(args[2:], d)
	default:
		fmt.Fprintln(d.Stderr, evalUsage)
		return 2
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errRefused):
		return 2
	case errors.Is(err, errFlags):
		return 2
	case errors.Is(err, errJobCheck):
		return 2
	}
	fmt.Fprintln(d.Stderr, "agent-lab:", err)
	return 2
}

var (
	// errRefused means the command printed its plan and stopped for lack of --yes.
	errRefused = errors.New("refused without --yes")
	// errFlags means the flag package already reported the problem.
	errFlags = errors.New("bad flags")
	// errJobCheck means jobcheck already printed a failure for at least one file.
	errJobCheck = errors.New("jobcheck failed")
)

func (d evalDeps) env(key string) string {
	if d.Getenv == nil {
		return ""
	}
	return d.Getenv(key)
}

func (d evalDeps) readFile(path string) ([]byte, error) {
	if d.ReadFile == nil {
		return os.ReadFile(path)
	}
	return d.ReadFile(path)
}

func checkVerifyLogDir(dir string, probe func(string) error) error {
	if dir == "" {
		return nil
	}
	if err := probe(dir); err != nil {
		return fmt.Errorf("verify_log_dir %s is not writable (%w); corpus runs as a cluster Job", dir, err)
	}
	return nil
}

func probeVerifyLogDir(dir string) error {
	f, err := os.CreateTemp(dir, ".agent-lab-eval-probe-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

func (d evalDeps) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("eval om-review "+name, flag.ContinueOnError)
	fs.SetOutput(d.Stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errFlags
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return nil
}

// requireFlag fails when a path flag is empty after its env default.
func requireFlag(name, env string, v string) error {
	if v == "" {
		return fmt.Errorf("--%s is required (or set %s)", name, env)
	}
	return nil
}

// scratchDir returns the scratch directory to use and a func removing it. A
// scratch the caller named is left in place; the default is a fresh temp dir.
func scratchDir(flagVal string) (string, func(), error) {
	if flagVal != "" {
		return flagVal, func() {}, nil
	}
	dir, err := os.MkdirTemp("", "agent-lab-eval-scratch-")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { os.RemoveAll(dir) }, nil
}

func evalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

func evalCorpus(args []string, d evalDeps) error {
	fs := d.flags("corpus")
	cfgPath := fs.String("config", evalcfg.Path(), "eval config file")
	repo := fs.String("repo", d.env("AGENT_LAB_EVAL_REPO"), "repo to select landings from (env AGENT_LAB_EVAL_REPO)")
	ledger := fs.String("ledger", d.env("AGENT_LAB_EVAL_LEDGER"), "landing ledger JSONL (env AGENT_LAB_EVAL_LEDGER)")
	out := fs.String("out", defaultManifest, "manifest to write")
	scratch := fs.String("scratch", d.env("AGENT_LAB_EVAL_SCRATCH"), "scratch dir for checkouts (env AGENT_LAB_EVAL_SCRATCH; default a temp dir)")
	seed := fs.Int64("seed", 0, "selection seed (default from config)")
	since := fs.String("since", "", "skip landings before this RFC 3339 time (default min_landed_at from config; an empty value means no cutoff)")
	yes := fs.Bool("yes", false, "go ahead; without it, print what would happen and exit 2")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireFlag("repo", "AGENT_LAB_EVAL_REPO", *repo); err != nil {
		return err
	}
	if err := requireFlag("ledger", "AGENT_LAB_EVAL_LEDGER", *ledger); err != nil {
		return err
	}
	cfg, err := evalcfg.Load(*cfgPath)
	if err != nil {
		return err
	}
	seedSet, sinceSet := false, false
	fs.Visit(func(f *flag.Flag) {
		seedSet = seedSet || f.Name == "seed"
		sinceSet = sinceSet || f.Name == "since"
	})
	if !seedSet {
		*seed = cfg.Seed
	}
	if !sinceSet {
		*since = cfg.MinLandedAt
	}
	if _, _, err := corpus.ParseCutoff(*since); err != nil {
		return err
	}
	spare := cfg.Spare // 0 means Build's default, Seeded/2.
	if spare == 0 {
		spare = cfg.Seeded / 2
	}
	if !*yes {
		fmt.Fprintf(d.Stdout, "corpus: would select %d seeded and %d unmodified cases from %s (ledger %s, seed %d, landed since %s).\n",
			cfg.Seeded, cfg.Unmodified, *repo, *ledger, *seed, sinceText(*since))
		fmt.Fprintf(d.Stdout, "Seeded and up to %d spare landings are mutated and verified, at most one `%s` per mutant tried (timeout %s each).\n",
			spare, strings.Join(cfg.VerifyCmd, " "), cfg.VerifyTimeout())
		fmt.Fprintln(d.Stdout, "It checks out scratch worktrees and runs the verify command there with a throwaway HOME.")
		if dir := cfg.VerifyLogDir; dir != "" {
			fmt.Fprintf(d.Stdout, "The configured verify command needs a writable %s (verify_log_dir).\n", dir)
		}
		fmt.Fprintf(d.Stdout, "Would write %s. Re-run with --yes to proceed.\n", *out)
		return errRefused
	}
	probe := d.ProbeDir
	if probe == nil {
		probe = probeVerifyLogDir
	}
	if err := checkVerifyLogDir(cfg.VerifyLogDir, probe); err != nil {
		return err
	}

	rows, sum, err := corpus.ReadLedger(*ledger)
	if err != nil {
		return err
	}
	ctx, stop := evalContext()
	defer stop()
	gocache, err := goEnv(ctx, d.X, "GOCACHE")
	if err != nil {
		return err
	}
	gomod, err := goEnv(ctx, d.X, "GOMODCACHE")
	if err != nil {
		return err
	}
	sd, cleanScratch, err := scratchDir(*scratch)
	if err != nil {
		return err
	}
	defer cleanScratch()
	home, err := os.MkdirTemp("", "agent-lab-eval-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)

	progress := *out + ".progress.jsonl"
	skipOps := make([]mutate.Op, len(cfg.SkipOps))
	for i, name := range cfg.SkipOps {
		skipOps[i] = mutate.Op(name)
	}
	m, err := corpus.Build(ctx, d.X, corpus.BuildOptions{
		Repo: *repo, Rig: "gastown", Scratch: sd, LedgerSHA256: sum, MinLandedAt: *since, VerifyExec: d.VerifyX, Progress: progress,
		Seed: *seed, Seeded: cfg.Seeded, Unmodified: cfg.Unmodified, MinGoAdded: cfg.MinGoAdded, MaxPerOp: cfg.MaxPerOp, SkipOps: skipOps, Spare: cfg.Spare,
		Verify: corpus.VerifyOptions{Cmd: cfg.VerifyCmd, Timeout: cfg.VerifyTimeout(), Home: home, GoCache: gocache, GoModCache: gomod},
		Log:    func(format string, a ...any) { fmt.Fprintf(d.Stderr, "corpus: "+format+"\n", a...) },
	}, rows)
	if err != nil {
		return err
	}
	if err := corpus.Save(*out, m); err != nil {
		return err
	}
	s, u := m.Counts()
	fmt.Fprintf(d.Stdout, "corpus: wrote %s: %d seeded, %d unmodified cases\n", *out, s, u)
	remove := d.Remove
	if remove == nil {
		remove = os.Remove
	}
	if err := remove(progress); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("corpus: remove progress %s: %w", progress, err)
	}
	return nil
}

func sinceText(since string) string {
	if since == "" {
		return "any time"
	}
	return since
}

// goEnv returns the value of one `go env` variable.
func goEnv(ctx context.Context, x execx.Exec, key string) (string, error) {
	o, err := x.Run(ctx, "", nil, "go", "env", key)
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", key, err)
	}
	v := strings.TrimSpace(string(o.Stdout))
	if o.Exit != 0 || v == "" {
		return "", fmt.Errorf("go env %s: exit %d, value %q", key, o.Exit, v)
	}
	return v, nil
}

func evalRun(args []string, d evalDeps) error {
	fs := d.flags("run")
	cfgPath := fs.String("config", evalcfg.Path(), "eval config file")
	manifest := fs.String("manifest", defaultManifest, "corpus manifest")
	armList := fs.String("arms", "", "comma-separated arms to run (default all configured)")
	parallel := fs.Int("parallel", 0, "cases in flight at once (default from config)")
	limit := fs.Int("limit", 0, "run only the first N cases (0 = all)")
	force := fs.Bool("force", false, "re-run and overwrite stored results")
	yes := fs.Bool("yes", false, "go ahead; without it, print the plan and exit 2")
	date := fs.String("date", d.Now().UTC().Format("2006-01-02"), "results date directory")
	repo := fs.String("repo", d.env("AGENT_LAB_EVAL_REPO"), "repo the cases were selected from (env AGENT_LAB_EVAL_REPO)")
	scratch := fs.String("scratch", d.env("AGENT_LAB_EVAL_SCRATCH"), "scratch dir for checkouts (env AGENT_LAB_EVAL_SCRATCH; default a temp dir)")
	resultsRoot := fs.String("results", defaultResults, "results root directory")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if err := requireFlag("repo", "AGENT_LAB_EVAL_REPO", *repo); err != nil {
		return err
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
	arms, err := pickArms(all, *armList)
	if err != nil {
		return err
	}
	if *parallel == 0 {
		*parallel = cfg.Parallel
	}

	// Cases run in parallel and share Stderr.
	var logMu sync.Mutex
	// scratch is resolved only once the run is approved.
	var sd string
	omOpts := omrun.Options{OmBin: cfg.OmBin, Depth: cfg.OmDepth, Threshold: cfg.OmThreshold, Timeout: cfg.OmTimeout(), Now: d.Now}
	o := runner.Options{
		Manifest: m, Arms: arms, ResultsRoot: *resultsRoot, Date: *date,
		Parallel: *parallel, Limit: *limit, Force: *force,
		Materialize: func(ctx context.Context, c corpus.Case) (string, func() error, error) {
			return corpus.Materialize(ctx, d.X, *repo, sd, c)
		},
		Review: func(ctx context.Context, c corpus.Case, a omrun.Arm, checkout string) (results.Result, error) {
			home, err := os.MkdirTemp("", "agent-lab-eval-om-")
			if err != nil {
				return results.Result{}, err
			}
			defer os.RemoveAll(home)
			oo := omOpts
			oo.ConfigHome = home
			return omrun.Review(ctx, d.X, c, a, checkout, oo)
		},
		Log: func(format string, a ...any) {
			logMu.Lock()
			defer logMu.Unlock()
			fmt.Fprintf(d.Stderr, "run: "+format+"\n", a...)
		},
	}
	plan, record, stored, mixed, err := planRun(o)
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "plan: %d cases, %d arms (%s), %d reviews to run, %d already stored, results in %s\n",
		plan.Cases, plan.Arms, armNames(arms), plan.Reviews, plan.Skipped, filepath.Join(*resultsRoot, *date))
	fmt.Fprintln(d.Stdout, "warning: sonnet reviews draw on Pro Max limits.")
	if !*yes {
		fmt.Fprintln(d.Stdout, "Re-run with --yes to proceed.")
		return errRefused
	}

	ctx, stop := evalContext()
	defer stop()
	if o.OmVersion, err = omrun.OmVersion(ctx, d.X, cfg.OmBin); err != nil {
		return err
	}
	// A partly stored arm keeps the entry its earlier run wrote; this run may
	// only add results under the same provenance.
	if err = checkMixed(*resultsRoot, *date, cfg, mixed, d.Commit, o.OmVersion, d.Now()); err != nil {
		return err
	}
	var clean func()
	if sd, clean, err = scratchDir(*scratch); err != nil {
		return err
	}
	defer clean()
	// Record the run before any review starts so the results directory always
	// says which model and command produced each arm's verdicts. A wholly
	// stored arm keeps the entry it already has; one stored before run.json
	// existed gets an entry saying nobody recorded its provenance.
	if len(record) > 0 {
		if err := recordRun(*resultsRoot, *date, cfg, record, d.Commit, o.OmVersion, d.Now()); err != nil {
			return err
		}
	}
	if err := recordStored(*resultsRoot, *date, stored, d.Now()); err != nil {
		return err
	}
	st, err := runner.Run(ctx, o)
	fmt.Fprintf(d.Stdout, "run: ran %d, skipped %d, errored %d\n", st.Ran, st.Skipped, st.Errored)
	return err
}

// planRun returns what the run would do, the arms it will review, the arms
// whose results are all stored and the arms only partly stored. A partly
// stored arm is resolved later, once the om version is known: run.json names
// one model, commit and om version per arm. Every selected arm lands in
// exactly one of the three lists.
func planRun(o runner.Options) (runner.Plan, []omrun.Arm, []omrun.Arm, []omrun.Arm, error) {
	plan := runner.Plan{Arms: len(o.Arms)}
	var record, stored, mixed []omrun.Arm
	for _, a := range o.Arms {
		one := o
		one.Arms = []omrun.Arm{a}
		p, err := runner.MakePlan(one)
		if err != nil {
			return runner.Plan{}, nil, nil, nil, err
		}
		plan.Cases, plan.Reviews, plan.Skipped = p.Cases, plan.Reviews+p.Reviews, plan.Skipped+p.Skipped
		switch {
		case p.Reviews == 0:
			stored = append(stored, a)
		case p.Skipped > 0:
			mixed = append(mixed, a)
		default:
			record = append(record, a)
		}
	}
	return plan, record, stored, mixed, nil
}

// recordStored gives a wholly stored arm an entry when run.json has none, for
// stored results that carry no provenance. The entry says so in
// every provenance field rather than claiming this run produced the verdicts;
// an arm that already has an entry keeps it untouched.
func recordStored(root, date string, stored []omrun.Arm, started time.Time) error {
	if len(stored) == 0 {
		return nil
	}
	rec, _, err := results.ReadRun(root, date)
	if err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	const unknown = "unknown (stored before run.json)"
	var entries []results.RunArm
	for _, a := range stored {
		if slices.ContainsFunc(rec.Arms, func(e results.RunArm) bool { return e.Name == a.Name }) {
			continue
		}
		entries = append(entries, results.RunArm{
			Name: a.Name, Model: unknown, Backend: []string{unknown},
			HarnessCommit: unknown, OmVersion: unknown,
			Started: started.UTC().Format(time.RFC3339),
		})
	}
	if len(entries) == 0 {
		return nil
	}
	if err := results.WriteRun(root, date, entries); err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	return nil
}

// checkMixed refuses a partly stored arm unless the run.json entry an earlier
// run wrote matches what this run would write. The entry itself is left as it
// is: the stored verdicts keep the provenance they were recorded under. An arm
// with no stored entry, or one naming another model, backend, commit or om
// version, is refused because one entry cannot describe both sets of verdicts.
func checkMixed(root, date string, cfg evalcfg.Config, mixed []omrun.Arm, commit, omVersion string, started time.Time) error {
	if len(mixed) == 0 {
		return nil
	}
	stored, _, err := results.ReadRun(root, date)
	if err != nil {
		return fmt.Errorf("run record: %w", err)
	}
	byName := make(map[string]results.RunArm, len(stored.Arms))
	for _, a := range stored.Arms {
		byName[a.Name] = a
	}
	want, err := runArms(cfg, mixed, commit, omVersion, started)
	if err != nil {
		return err
	}
	for _, w := range want {
		if old, ok := byName[w.Name]; !ok || !sameProvenance(old, w) {
			return fmt.Errorf("run record: arm %q has stored results but no run.json entry for this model, backend, commit and om version; use --force or a new --date", w.Name)
		}
	}
	return nil
}

// sameProvenance reports whether two entries name the same model and command
// that produced an arm's verdicts. started differs by run and is not compared.
func sameProvenance(a, b results.RunArm) bool {
	return a.Model == b.Model && a.HarnessCommit == b.HarnessCommit &&
		a.OmVersion == b.OmVersion && slices.Equal(a.Backend, b.Backend)
}

// pickArms selects the named arms, in config order. An empty list selects all.
func pickArms(all []omrun.Arm, list string) ([]omrun.Arm, error) {
	if list == "" {
		return all, nil
	}
	want := map[string]bool{}
	for _, n := range strings.Split(list, ",") {
		n = strings.TrimSpace(n)
		if want[n] {
			return nil, fmt.Errorf("--arms: duplicate arm %q", n)
		}
		want[n] = true
	}
	var out []omrun.Arm
	for _, a := range all {
		if want[a.Name] {
			out = append(out, a)
			delete(want, a.Name)
		}
	}
	if len(want) > 0 {
		var bad []string
		for n := range want {
			bad = append(bad, fmt.Sprintf("%q", n))
		}
		sort.Strings(bad)
		return nil, fmt.Errorf("--arms: unknown arm %s (configured: %s)", strings.Join(bad, ", "), armNames(all))
	}
	return out, nil
}

func armNames(arms []omrun.Arm) string {
	n := make([]string, len(arms))
	for i, a := range arms {
		n[i] = a.Name
	}
	return strings.Join(n, ", ")
}

// evalJobCheck runs CheckJobManifest over each named manifest. It prints one
// line per file to Stdout in argument order and keeps going after a failure, so
// every problem shows in one pass. A file it cannot read is reported with its
// path. It returns errJobCheck when any file failed or could not be read.
func evalJobCheck(args []string, d evalDeps) error {
	if len(args) == 0 {
		fmt.Fprintln(d.Stderr, evalUsage)
		return errJobCheck
	}
	bad := false
	for _, path := range args {
		b, err := d.readFile(path)
		if err != nil {
			fmt.Fprintf(d.Stdout, "%s: cannot read: %v\n", path, err)
			bad = true
			continue
		}
		if err := corpus.CheckJobManifest(b); err != nil {
			fmt.Fprintf(d.Stdout, "%s: %v\n", path, err)
			bad = true
			continue
		}
		fmt.Fprintf(d.Stdout, "ok %s\n", path)
	}
	if bad {
		return errJobCheck
	}
	return nil
}

func evalReport(args []string, d evalDeps) error {
	fs := d.flags("report")
	cfgPath := fs.String("config", evalcfg.Path(), "eval config file")
	resultsRoot := fs.String("results", defaultResults, "results root directory")
	date := fs.String("date", "", "results date directory (default the latest)")
	manifest := fs.String("manifest", defaultManifest, "corpus manifest")
	asJSON := fs.Bool("json", false, "print JSON instead of markdown")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	cfg, err := evalcfg.Load(*cfgPath)
	if err != nil {
		return err
	}
	m, err := corpus.Load(*manifest)
	if err != nil {
		return err
	}
	if *date == "" {
		if *date, err = latestDate(*resultsRoot); err != nil {
			return err
		}
	}
	rs, err := results.ReadDate(*resultsRoot, *date)
	if err != nil {
		return err
	}
	sums, err := score.Summarise(m.Cases, rs, cfg.ToleranceLines)
	if err != nil {
		return err
	}
	by := map[string]score.ArmSummary{}
	for _, s := range sums {
		by[s.Arm] = s
	}
	if _, ok := by[cfg.Baseline]; !ok {
		return fmt.Errorf("no results for baseline arm %q under %s", cfg.Baseline, filepath.Join(*resultsRoot, *date))
	}
	costs, err := results.ReadCosts(*resultsRoot, *date)
	if err != nil {
		return err
	}
	cells, err := score.CostCells(sums, costs)
	if err != nil {
		return err
	}
	comparisons, err := score.Compare(sums, cfg.Baseline, cfg.ScoreBar())
	if err != nil {
		return err
	}
	md, err := score.RenderTable(sums, cfg.Baseline, comparisons, cells)
	if err != nil {
		return err
	}
	md = strings.Replace(md, "\n## Known limits", score.LandingRuleSection(sums)+score.LocatedSection(sums)+"\n## Known limits", 1)
	if err := os.WriteFile(filepath.Join(*resultsRoot, *date, "summary.md"), []byte(md), 0o644); err != nil {
		return err
	}
	if !*asJSON {
		_, err = io.WriteString(d.Stdout, md)
		return err
	}
	b, err := json.MarshalIndent(struct {
		Date        string             `json:"date"`
		Baseline    string             `json:"baseline"`
		Comparisons []score.Comparison `json:"comparisons"`
		Arms        []score.ArmSummary `json:"arms"`
		Costs       map[string]float64 `json:"costs"`
	}{*date, cfg.Baseline, comparisons, sums, costs}, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(d.Stdout, "%s\n", b)
	return err
}

// latestDate is the lexically greatest date directory under root.
func latestDate(root string) (string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	latest := ""
	for _, e := range ents {
		if e.IsDir() && results.SafeName(e.Name()) && e.Name() > latest {
			latest = e.Name()
		}
	}
	if latest == "" {
		return "", fmt.Errorf("no results under %s", root)
	}
	return latest, nil
}
