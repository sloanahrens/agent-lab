// Package runner is the run stage of the om-review eval: for each case it
// materialises one scratch checkout, runs every arm's review on it and stores
// one result per (case, arm). Every side effect is injected.
package runner

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sync"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// Materializer builds a checkout of the case's reviewable commit. cleanup is
// called exactly once when the case is done, whatever happened.
type Materializer func(ctx context.Context, c corpus.Case) (checkout string, cleanup func() error, err error)

// Reviewer runs one arm's om review on a checkout. A returned error is a
// harness failure; om failures belong in a Status "error" Result.
type Reviewer func(ctx context.Context, c corpus.Case, a omrun.Arm, checkout string) (results.Result, error)

// Options configure a run. ResultsRoot, Date and the arm name locate where
// each arm writes (results.Dir).
type Options struct {
	Manifest    corpus.Manifest
	Arms        []omrun.Arm
	ResultsRoot string
	Date        string
	Parallel    int  // number of cases in flight at once, >= 1
	Limit       int  // 0 = all cases; otherwise the first Limit in manifest order
	Force       bool // re-run and overwrite even stored ok results
	OmVersion   string
	Materialize Materializer
	Review      Reviewer
	Log         func(format string, args ...any) // nil = silent
}

// Plan says what Run would do. Reviews is the number of reviews it would
// execute; Skipped the (case, arm) pairs already stored as ok.
type Plan struct{ Cases, Arms, Reviews, Skipped int }

// Stats is what a run did. Ran counts results written this run, including
// those with Status error, which Errored counts again.
type Stats struct{ Ran, Skipped, Errored int }

func (o Options) validate() error {
	switch {
	case o.Parallel < 1:
		return errors.New("runner: parallel must be at least 1")
	case o.Limit < 0:
		return errors.New("runner: limit must not be negative")
	case len(o.Arms) == 0:
		return errors.New("runner: at least one arm is required")
	case o.ResultsRoot == "":
		return errors.New("runner: empty results root")
	case !results.SafeName(o.Date):
		return fmt.Errorf("runner: unsafe date %q", o.Date)
	case o.Materialize == nil:
		return errors.New("runner: nil Materialize")
	case o.Review == nil:
		return errors.New("runner: nil Review")
	}
	seen := map[string]bool{}
	for _, a := range o.Arms {
		if !results.SafeName(a.Name) {
			return fmt.Errorf("runner: unsafe arm name %q", a.Name)
		}
		if seen[a.Name] {
			return fmt.Errorf("runner: duplicate arm %q", a.Name)
		}
		seen[a.Name] = true
	}
	return o.Manifest.Validate()
}

func (o Options) cases() []corpus.Case {
	cs := o.Manifest.Cases
	if o.Limit > 0 && o.Limit < len(cs) {
		cs = cs[:o.Limit]
	}
	return cs
}

func (o Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// todo is one arm that still needs a review of a case. overwrite is set when
// a stored result is being replaced.
type todo struct {
	arm       omrun.Arm
	dir       string
	overwrite bool
}

// pending works out which arms still need a review of c and how many pairs
// are already stored as ok.
func (o Options) pending(c corpus.Case) (work []todo, skipped int, err error) {
	for _, a := range o.Arms {
		dir, err := results.Dir(o.ResultsRoot, o.Date, a.Name)
		if err != nil {
			return nil, 0, err
		}
		old, found, err := results.Get(dir, c.ID)
		if err != nil {
			return nil, 0, err
		}
		if found && old.Status == results.StatusOK && !o.Force {
			skipped++
			continue
		}
		work = append(work, todo{arm: a, dir: dir, overwrite: found})
	}
	return work, skipped, nil
}

// MakePlan validates o and counts the work Run would do from stored results.
func MakePlan(o Options) (Plan, error) {
	if err := o.validate(); err != nil {
		return Plan{}, err
	}
	p := Plan{Arms: len(o.Arms)}
	for _, c := range o.cases() {
		work, skipped, err := o.pending(c)
		if err != nil {
			return Plan{}, fmt.Errorf("case %s: %w", c.ID, err)
		}
		p.Cases++
		p.Reviews += len(work)
		p.Skipped += skipped
	}
	return p, nil
}

type run struct {
	o      Options
	mu     sync.Mutex
	stats  Stats
	err    error
	failed chan struct{} // closed on the first harness failure
}

func (r *run) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		r.err = err
		close(r.failed)
	}
}

func (r *run) add(ran, skipped, errored int) {
	r.mu.Lock()
	r.stats.Ran += ran
	r.stats.Skipped += skipped
	r.stats.Errored += errored
	r.mu.Unlock()
}

// Run reviews every case with every arm that lacks an ok result. The first
// harness failure stops new cases, lets in-flight ones finish and is returned
// with the Stats so far; a cancelled ctx returns ctx.Err() the same way.
func Run(ctx context.Context, o Options) (Stats, error) {
	if err := o.validate(); err != nil {
		return Stats{}, err
	}
	r := &run{o: o, failed: make(chan struct{})}
	sem := make(chan struct{}, o.Parallel)
	var wg sync.WaitGroup
dispatch:
	for _, c := range o.cases() {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break dispatch
		case <-r.failed:
			break dispatch
		}
		// A free slot can race with a failure or cancel; honour them first.
		if ctx.Err() != nil {
			<-sem
			break
		}
		select {
		case <-r.failed:
			<-sem
			break dispatch
		default:
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			r.doCase(ctx, c)
		}()
	}
	wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.stats, r.err
	}
	return r.stats, ctx.Err()
}

// doCase reviews every pending arm of c. A harness failure is recorded with
// r.fail before the checkout's cleanup runs: cleanup frees the slot that
// dispatch waits on, so the failure must already be known when it does.
func (r *run) doCase(ctx context.Context, c corpus.Case) {
	var cleanup func() error
	var err error
	defer func() {
		if err != nil {
			r.fail(fmt.Errorf("case %s: %w", c.ID, err))
		}
		if cleanup != nil {
			if cerr := cleanup(); cerr != nil {
				r.o.logf("case %s: cleanup: %v", c.ID, cerr)
			}
		}
	}()
	cleanup, err = r.review(ctx, c)
}

// review materialises c and runs its pending arms on the checkout. cleanup is
// the checkout's cleanup, nil when none was made, and is returned with any
// error so the caller can run it.
func (r *run) review(ctx context.Context, c corpus.Case) (cleanup func() error, err error) {
	o := r.o
	work, skipped, err := o.pending(c)
	if err != nil {
		return nil, err
	}
	r.add(0, skipped, 0)
	if len(work) == 0 {
		return nil, nil
	}
	checkout, cleanup, err := o.Materialize(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("materialize: %w", err)
	}
	var mf *results.MutatedFunc
	if c.Kind == corpus.Seeded {
		if mf, err = mutatedFunc(checkout, c.Mutation); err != nil {
			o.logf("case %s: mutated function not recorded: %v", c.ID, err)
		}
	}
	for _, w := range work {
		if ctx.Err() != nil {
			return cleanup, nil
		}
		res, err := o.Review(ctx, c, w.arm, checkout)
		if err != nil {
			return cleanup, fmt.Errorf("arm %s: %w", w.arm.Name, err)
		}
		if res.CaseID != c.ID || res.Arm != w.arm.Name {
			return cleanup, fmt.Errorf("arm %s: reviewer returned a result for %s/%s", w.arm.Name, res.CaseID, res.Arm)
		}
		res.OmVersion = o.OmVersion
		res.MutatedFunc = mf
		if err := results.Write(w.dir, res, w.overwrite || o.Force); err != nil {
			return cleanup, fmt.Errorf("arm %s: %w", w.arm.Name, err)
		}
		errored := 0
		if res.Status == results.StatusError {
			errored = 1
		}
		r.add(1, 0, errored)
		o.logf("case %s arm %s: %s", c.ID, w.arm.Name, res.Status)
	}
	return cleanup, nil
}

// mutatedFunc returns the line range of the top-level function containing mu.Line, doc excluded.
func mutatedFunc(checkout string, mu *corpus.MutationRef) (*results.MutatedFunc, error) {
	if !filepath.IsLocal(mu.File) {
		return nil, fmt.Errorf("mutation file %q is outside the checkout", mu.File)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(checkout, filepath.FromSlash(mu.File)), nil, 0)
	if err != nil {
		return nil, err
	}
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			if start, end := fset.Position(fd.Pos()).Line, fset.Position(fd.End()).Line; start <= mu.Line && mu.Line <= end {
				return &results.MutatedFunc{Start: start, End: end}, nil
			}
		}
	}
	return nil, fmt.Errorf("no top-level function contains line %d", mu.Line)
}
