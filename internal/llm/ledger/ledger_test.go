package ledger

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

func newL(t *testing.T) *Ledger {
	l := Open(t.TempDir(), 2*time.Second)
	l.now = func() time.Time { return time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC) }
	return l
}

func TestReserveSettleSum(t *testing.T) {
	l := newL(t)
	r, err := l.Reserve("eval", "m", 1.00, 50)
	if err != nil {
		t.Fatal(err)
	}
	tot, _ := l.MonthTotal(l.now())
	if tot.USD != 1.00 || tot.Open != 1 {
		t.Fatalf("after reserve: %+v", tot)
	}
	if err := l.Settle(r, 100, 50, 0.25, false); err != nil {
		t.Fatal(err)
	}
	tot, _ = l.MonthTotal(l.now())
	if tot.USD != 0.25 || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("after settle: %+v", tot)
	}
}

func TestUnbilledSettleIsZero(t *testing.T) {
	l := newL(t)
	r, _ := l.Reserve("eval", "m", 1, 50)
	l.Settle(r, 0, 0, 0, true)
	if tot, _ := l.MonthTotal(l.now()); tot.USD != 0 {
		t.Fatalf("%+v", tot)
	}
}

func TestCapRefusesWorstCase(t *testing.T) {
	l := newL(t)
	if _, err := l.Reserve("eval", "m", 49.5, 50); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve("eval", "m", 0.6, 50); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v, want ErrCapExceeded", err)
	}
	if _, err := l.Reserve("eval", "m", 0.5, 50); err != nil {
		t.Fatalf("exactly at cap must pass: %v", err)
	}
}

func TestMonthRollover(t *testing.T) {
	l := newL(t)
	l.Reserve("eval", "m", 40, 50)
	l.now = func() time.Time { return time.Date(2026, 11, 1, 0, 0, 1, 0, time.UTC) }
	if _, err := l.Reserve("eval", "m", 40, 50); err != nil {
		t.Fatalf("new month starts at zero: %v", err)
	}
}

func TestCorruptLineFailsClosed(t *testing.T) {
	l := newL(t)
	dir := filepath.Join(l.dir, "ledger")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte("{not json\n"), 0o600)
	if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
		t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
	}
}

func TestConcurrentReservesNeverExceedCap(t *testing.T) {
	l := newL(t)
	const cap, each, n = 10.0, 1.0, 40
	var granted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.Reserve("eval", "m", each, cap); err == nil {
				granted.Add(1)
			} else if !errors.Is(err, llm.ErrCapExceeded) && !errors.Is(err, llm.ErrLedgerBusy) {
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if g := granted.Load(); g > 10 {
		t.Fatalf("granted %d reserves of $1 under a $10 cap", g)
	}
	tot, _ := l.MonthTotal(l.now())
	if tot.USD > cap {
		t.Fatalf("total %v exceeds cap", tot.USD)
	}
}

func TestReserveRejectsBadAmounts(t *testing.T) {
	l := newL(t)
	for _, worst := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := l.Reserve("eval", "m", worst, 50); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("worstUSD %v: err = %v, want ErrInvalidRequest", worst, err)
		}
	}
	for _, capv := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := l.Reserve("eval", "m", 1, capv); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("capUSD %v: err = %v, want ErrInvalidRequest", capv, err)
		}
	}
	if tot, err := l.MonthTotal(l.now()); err != nil || tot != (Total{}) {
		t.Fatalf("rejected reserves must write nothing: %+v, %v", tot, err)
	}
}

func TestSettleRejectsBadAmounts(t *testing.T) {
	l := newL(t)
	r, err := l.Reserve("eval", "m", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, usd := range []float64{-0.5, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := l.Settle(r, 1, 1, usd, false); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("usd %v: err = %v, want ErrInvalidRequest", usd, err)
		}
	}
	for _, n := range []int{-1} {
		if err := l.Settle(r, n, 0, 0.5, false); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("in %d: err = %v, want ErrInvalidRequest", n, err)
		}
		if err := l.Settle(r, 0, n, 0.5, false); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("out %d: err = %v, want ErrInvalidRequest", n, err)
		}
	}
}

func TestNegativeReserveCannotLowerMonthTotal(t *testing.T) {
	l := newL(t)
	if _, err := l.Reserve("eval", "m", 5, 50); err != nil {
		t.Fatal(err)
	}
	before, err := l.MonthTotal(l.now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve("eval", "m", -1000, 50); !errors.Is(err, llm.ErrInvalidRequest) {
		t.Fatalf("negative worst case: err = %v, want ErrInvalidRequest", err)
	}
	after, err := l.MonthTotal(l.now())
	if err != nil {
		t.Fatal(err)
	}
	if after.USD != before.USD || after != before {
		t.Fatalf("total changed: %+v -> %+v", before, after)
	}
}

func TestHandEditedNegativeLineIsCorrupt(t *testing.T) {
	l := newL(t)
	dir := filepath.Join(l.dir, "ledger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"v":1,"id":"c_1","kind":"reserve","ts":"2026-10-10T00:00:00Z","usd":10}
{"v":1,"id":"c_1","kind":"settle","ts":"2026-10-10T00:00:01Z","usd":-5}
`
	if err := os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
		t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
	}
}

func TestNonFiniteLineIsCorrupt(t *testing.T) {
	l := newL(t)
	dir := filepath.Join(l.dir, "ledger")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A JSON number that overflows float64 must still fail closed rather than
	// counting as +Inf spend.
	line := `{"v":1,"id":"c_1","kind":"reserve","ts":"2026-10-10T00:00:00Z","usd":1e999}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-10.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
		t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
	}
}
