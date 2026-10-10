package ledger

import (
	"errors"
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
