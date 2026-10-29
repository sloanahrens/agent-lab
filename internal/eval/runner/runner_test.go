package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

const date = "2026-10-11"

var arms = []omrun.Arm{{Name: "flash", Backend: []string{"x"}}, {Name: "sonnet", Backend: []string{"y"}}}

func manifest(n int) corpus.Manifest {
	m := corpus.Manifest{Version: corpus.ManifestVersion, Seed: 1, Repo: "r", LedgerSHA256: "l"}
	for i := 0; i < n; i++ {
		m.Cases = append(m.Cases, corpus.Case{
			ID: fmt.Sprintf("c%02d", i), Rig: "rig", Bead: "b-1",
			Base: strings.Repeat("a", 40), Landed: strings.Repeat("b", 40),
			Kind: corpus.Unmodified, Recorded: "approve",
		})
	}
	return m
}

// fake counts materialisations, cleanups, reviews and concurrency.
type fake struct {
	mu                sync.Mutex
	materialized      map[string]int
	cleaned           map[string]int
	reviewed          []string // "case/arm"
	checkouts         map[string]string
	cur, max          atomic.Int32
	failReview        string // case id whose Review returns a harness error
	failMaterialize   string
	statusFor         func(c corpus.Case, a omrun.Arm) string
	cleanupErr        error
	onReview          func(c corpus.Case)
	reviewCtxCanceled atomic.Bool
}

func newFake() *fake {
	return &fake{materialized: map[string]int{}, cleaned: map[string]int{}, checkouts: map[string]string{}}
}

func (f *fake) materialize(ctx context.Context, c corpus.Case) (string, func() error, error) {
	if c.ID == f.failMaterialize {
		return "", nil, errors.New("materialize boom")
	}
	f.mu.Lock()
	f.materialized[c.ID]++
	f.mu.Unlock()
	return "/co/" + c.ID, func() error {
		f.mu.Lock()
		f.cleaned[c.ID]++
		f.mu.Unlock()
		return f.cleanupErr
	}, nil
}

func (f *fake) review(ctx context.Context, c corpus.Case, a omrun.Arm, checkout string) (results.Result, error) {
	n := f.cur.Add(1)
	for {
		m := f.max.Load()
		if n <= m || f.max.CompareAndSwap(m, n) {
			break
		}
	}
	defer f.cur.Add(-1)
	if f.onReview != nil {
		f.onReview(c)
	}
	f.mu.Lock()
	f.reviewed = append(f.reviewed, c.ID+"/"+a.Name)
	f.checkouts[c.ID+"/"+a.Name] = checkout
	f.mu.Unlock()
	if c.ID == f.failReview {
		return results.Result{}, errors.New("review boom")
	}
	r := results.Result{CaseID: c.ID, Arm: a.Name, Status: results.StatusOK, WallMS: 5,
		Verdict: results.Verdict{Score: 0.9, Verdict: results.VerdictApprove}}
	if f.statusFor != nil && f.statusFor(c, a) == results.StatusError {
		r = results.Result{CaseID: c.ID, Arm: a.Name, Status: results.StatusError, Err: "om failed"}
	}
	return r, nil
}

func (f *fake) opts(t *testing.T, n int) Options {
	return Options{
		Manifest: manifest(n), Arms: arms, ResultsRoot: t.TempDir(), Date: date, Parallel: 1,
		OmVersion: "v9", Materialize: f.materialize, Review: f.review,
	}
}

func stored(t *testing.T, o Options, arm, id string) results.Result {
	t.Helper()
	dir, _ := results.Dir(o.ResultsRoot, o.Date, arm)
	r, ok, err := results.Get(dir, id)
	if err != nil || !ok {
		t.Fatalf("no stored result %s/%s: %v", arm, id, err)
	}
	return r
}

func TestRunWritesAllAndStampsVersion(t *testing.T) {
	f := newFake()
	o := f.opts(t, 3)
	st, err := Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st != (Stats{Ran: 6}) {
		t.Fatalf("stats %+v", st)
	}
	for _, c := range o.Manifest.Cases {
		for _, a := range arms {
			if r := stored(t, o, a.Name, c.ID); r.OmVersion != "v9" {
				t.Fatalf("om version %q", r.OmVersion)
			}
			if f.checkouts[c.ID+"/"+a.Name] != "/co/"+c.ID {
				t.Fatal("arm did not review the case checkout")
			}
		}
		if f.materialized[c.ID] != 1 || f.cleaned[c.ID] != 1 {
			t.Fatalf("%s: materialized %d cleaned %d", c.ID, f.materialized[c.ID], f.cleaned[c.ID])
		}
	}
}

func TestResumeSkipsOKRerunsErrored(t *testing.T) {
	f := newFake()
	o := f.opts(t, 2)
	f.statusFor = func(c corpus.Case, a omrun.Arm) string {
		if c.ID == "c00" && a.Name == "sonnet" {
			return results.StatusError
		}
		return results.StatusOK
	}
	st, err := Run(context.Background(), o)
	if err != nil || st.Ran != 4 || st.Errored != 1 {
		t.Fatalf("first run %+v %v", st, err)
	}
	f2 := newFake() // sonnet now succeeds
	o.Materialize, o.Review = f2.materialize, f2.review
	st, err = Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if st != (Stats{Ran: 1, Skipped: 3}) {
		t.Fatalf("second run %+v", st)
	}
	if len(f2.reviewed) != 1 || f2.reviewed[0] != "c00/sonnet" {
		t.Fatalf("reviewed %v", f2.reviewed)
	}
	if f2.materialized["c01"] != 0 {
		t.Fatal("fully stored case was materialised")
	}
	if r := stored(t, o, "sonnet", "c00"); r.Status != results.StatusOK {
		t.Fatalf("errored result not overwritten: %+v", r)
	}
}

func TestForceRerunsAll(t *testing.T) {
	f := newFake()
	o := f.opts(t, 2)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	f2 := newFake()
	o.Materialize, o.Review, o.Force = f2.materialize, f2.review, true
	o.OmVersion = "v10" // differs from stored, so overwrite needs force
	st, err := Run(context.Background(), o)
	if err != nil || st.Ran != 4 || st.Skipped != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if r := stored(t, o, "flash", "c00"); r.OmVersion != "v10" {
		t.Fatalf("not overwritten: %+v", r)
	}
}

func TestNoMaterializeWhenAllStored(t *testing.T) {
	f := newFake()
	o := f.opts(t, 2)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	f2 := newFake()
	o.Materialize, o.Review = f2.materialize, f2.review
	st, err := Run(context.Background(), o)
	if err != nil || st != (Stats{Skipped: 4}) {
		t.Fatalf("%+v %v", st, err)
	}
	if len(f2.materialized) != 0 || len(f2.reviewed) != 0 {
		t.Fatal("work done on a fully stored run")
	}
}

func TestLimit(t *testing.T) {
	f := newFake()
	o := f.opts(t, 5)
	o.Limit = 2
	st, err := Run(context.Background(), o)
	if err != nil || st.Ran != 4 {
		t.Fatalf("%+v %v", st, err)
	}
	if len(f.materialized) != 2 || f.materialized["c00"] != 1 || f.materialized["c01"] != 1 {
		t.Fatalf("materialized %v", f.materialized)
	}
	p, err := MakePlan(o)
	if err != nil || p.Cases != 2 {
		t.Fatalf("plan %+v %v", p, err)
	}
}

func TestParallelBound(t *testing.T) {
	f := newFake()
	// Hold every review until three are in flight at once, so the bound is
	// reached by construction rather than by luck of timing. A runner that
	// dispatches fewer than three never fills the barrier; instead of blocking
	// forever on the channel the reviews give up when this context expires and
	// the barrier says how many it did not reach.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var arrived atomic.Int32
	allIn := make(chan struct{})
	var opened, reported sync.Once
	release := func() { opened.Do(func() { close(allIn) }) }
	f.onReview = func(corpus.Case) {
		if arrived.Add(1) == 3 {
			release()
			return
		}
		select {
		case <-allIn:
		case <-ctx.Done():
			reported.Do(func() {
				t.Errorf("fewer than 3 reviews in flight: the runner dispatched fewer than 3 concurrent reviews, so the barrier was never reached")
			})
			release()
		}
	}
	o := f.opts(t, 9)
	o.Parallel = 3
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if m := f.max.Load(); m > 3 || m < 2 {
		t.Fatalf("max concurrency %d, want 2..3", m)
	}
	f = newFake()
	f.onReview = func(corpus.Case) { runtime.Gosched() }
	o = f.opts(t, 4)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if m := f.max.Load(); m != 1 {
		t.Fatalf("Parallel=1 ran %d at once", m)
	}
}

func TestCleanupOnReviewFailure(t *testing.T) {
	f := newFake()
	f.failReview = "c00"
	o := f.opts(t, 1)
	st, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "c00") || !strings.Contains(err.Error(), "review boom") {
		t.Fatalf("err %v", err)
	}
	if f.cleaned["c00"] != 1 || f.materialized["c00"] != 1 {
		t.Fatalf("cleaned %v materialized %v", f.cleaned, f.materialized)
	}
	if st.Ran != 0 {
		t.Fatalf("%+v", st)
	}
	if len(f.reviewed) != 1 {
		t.Fatalf("second arm ran after a harness failure: %v", f.reviewed)
	}
}

func TestCleanupErrorIsLoggedNotFatal(t *testing.T) {
	f := newFake()
	f.cleanupErr = errors.New("rm failed")
	o := f.opts(t, 1)
	var logs []string
	var mu sync.Mutex
	o.Log = func(format string, args ...any) {
		mu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "rm failed") {
		t.Fatalf("cleanup error not logged: %v", logs)
	}
}

func TestMaterializeFailureStopsNewWork(t *testing.T) {
	f := newFake()
	f.failMaterialize = "c01"
	o := f.opts(t, 6)
	st, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "c01") || !strings.Contains(err.Error(), "materialize boom") {
		t.Fatalf("err %v", err)
	}
	if st.Ran != 2 || len(f.materialized) != 1 {
		t.Fatalf("stats %+v materialized %v", st, f.materialized)
	}
}

func TestHarnessErrorLetsInFlightFinish(t *testing.T) {
	f := newFake()
	f.failReview = "c00"
	o := f.opts(t, 8)
	o.Parallel = 2
	// c00 fails only once c01 is in flight, and c01 finishes only after c00's
	// checkout was cleaned up (the last thing before Run records the failure),
	// so the failure is known before c01 frees its slot.
	c01InFlight, c00Cleaned := make(chan struct{}), make(chan struct{})
	var enter sync.Once
	f.onReview = func(c corpus.Case) {
		if c.ID == "c01" {
			enter.Do(func() { close(c01InFlight) })
			<-c00Cleaned
			return
		}
		<-c01InFlight
	}
	materialize := o.Materialize
	o.Materialize = func(ctx context.Context, c corpus.Case) (string, func() error, error) {
		dir, cleanup, err := materialize(ctx, c)
		if err != nil || c.ID != "c00" {
			return dir, cleanup, err
		}
		return dir, func() error {
			defer close(c00Cleaned)
			return cleanup()
		}, nil
	}
	st, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "c00") {
		t.Fatalf("err %v", err)
	}
	// c01 was in flight beside c00 and must have completed both arms.
	if st.Ran != 2 {
		t.Fatalf("in-flight case did not finish: %+v", st)
	}
	if len(f.materialized) != 2 {
		t.Fatalf("new cases dispatched after failure: %v", f.materialized)
	}
}

func TestErroredResultsAreDataNotFailures(t *testing.T) {
	f := newFake()
	f.statusFor = func(corpus.Case, omrun.Arm) string { return results.StatusError }
	o := f.opts(t, 2)
	st, err := Run(context.Background(), o)
	if err != nil || st != (Stats{Ran: 4, Errored: 4}) {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestContextCancelStopsDispatch(t *testing.T) {
	f := newFake()
	ctx, cancel := context.WithCancel(context.Background())
	f.onReview = func(c corpus.Case) {
		if c.ID == "c01" {
			cancel()
		}
	}
	o := f.opts(t, 6)
	st, err := Run(ctx, o)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if len(f.materialized) > 2 {
		t.Fatalf("dispatched after cancel: %v", f.materialized)
	}
	_ = st
}

func TestContextAlreadyCancelled(t *testing.T) {
	f := newFake()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, f.opts(t, 3))
	if !errors.Is(err, context.Canceled) || len(f.materialized) != 0 {
		t.Fatalf("err %v materialized %v", err, f.materialized)
	}
}

func TestReviewResultMismatchIsHarnessError(t *testing.T) {
	f := newFake()
	o := f.opts(t, 1)
	o.Review = func(ctx context.Context, c corpus.Case, a omrun.Arm, co string) (results.Result, error) {
		r, _ := f.review(ctx, c, a, co)
		r.Arm = "other"
		return r, nil
	}
	if _, err := Run(context.Background(), o); err == nil {
		t.Fatal("mismatched arm must fail")
	}
}

func TestMakePlanCounts(t *testing.T) {
	f := newFake()
	o := f.opts(t, 3)
	p, err := MakePlan(o)
	if err != nil || p != (Plan{Cases: 3, Arms: 2, Reviews: 6}) {
		t.Fatalf("%+v %v", p, err)
	}
	o.Limit = 1
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	o.Limit = 0
	p, _ = MakePlan(o)
	if p != (Plan{Cases: 3, Arms: 2, Reviews: 4, Skipped: 2}) {
		t.Fatalf("%+v", p)
	}
	o.Force = true
	p, _ = MakePlan(o)
	if p != (Plan{Cases: 3, Arms: 2, Reviews: 6}) {
		t.Fatalf("force plan %+v", p)
	}
}

func TestMakePlanCountsErroredAsWork(t *testing.T) {
	f := newFake()
	f.statusFor = func(c corpus.Case, a omrun.Arm) string {
		if a.Name == "flash" {
			return results.StatusError
		}
		return results.StatusOK
	}
	o := f.opts(t, 2)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	p, _ := MakePlan(o)
	if p != (Plan{Cases: 2, Arms: 2, Reviews: 2, Skipped: 2}) {
		t.Fatalf("%+v", p)
	}
}

func TestOptionValidation(t *testing.T) {
	f := newFake()
	cases := map[string]func(*Options){
		"parallel 0":    func(o *Options) { o.Parallel = 0 },
		"negative lim":  func(o *Options) { o.Limit = -1 },
		"no arms":       func(o *Options) { o.Arms = nil },
		"dup arm":       func(o *Options) { o.Arms = []omrun.Arm{arms[0], arms[0]} },
		"unsafe arm":    func(o *Options) { o.Arms = []omrun.Arm{{Name: "a/b", Backend: []string{"x"}}} },
		"unsafe date":   func(o *Options) { o.Date = "../x" },
		"empty date":    func(o *Options) { o.Date = "" },
		"nil materlze":  func(o *Options) { o.Materialize = nil },
		"nil review":    func(o *Options) { o.Review = nil },
		"bad manifest":  func(o *Options) { o.Manifest.Version = 99 },
		"empty cases":   func(o *Options) { o.Manifest.Cases = nil },
		"empty results": func(o *Options) { o.ResultsRoot = "" },
	}
	for name, mut := range cases {
		o := f.opts(t, 2)
		mut(&o)
		if _, err := MakePlan(o); err == nil {
			t.Errorf("%s: MakePlan accepted it", name)
		}
		if _, err := Run(context.Background(), o); err == nil {
			t.Errorf("%s: Run accepted it", name)
		}
	}
	if len(f.materialized) != 0 {
		t.Fatal("invalid options still did work")
	}
}

func TestCorruptStoredResultIsError(t *testing.T) {
	f := newFake()
	o := f.opts(t, 1)
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	dir, _ := results.Dir(o.ResultsRoot, o.Date, "flash")
	if err := writeFile(dir+"/c00.json", "{nope"); err != nil {
		t.Fatal(err)
	}
	if _, err := MakePlan(o); err == nil {
		t.Fatal("corrupt stored result must fail the plan")
	}
	if _, err := Run(context.Background(), o); err == nil {
		t.Fatal("corrupt stored result must fail the run")
	}
}

func writeFile(path, s string) error { return os.WriteFile(path, []byte(s), 0o644) }
