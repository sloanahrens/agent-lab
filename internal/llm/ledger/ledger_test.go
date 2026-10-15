package ledger

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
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

func readLines(t *testing.T, l *Ledger) []string {
	t.Helper()
	b, err := os.ReadFile(l.file(l.now()))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestOrphanReserveIsReclaimedByAnAppendedLine(t *testing.T) {
	l := newL(t).WithOrphanAfter(180 * time.Second)
	start := l.now()
	if _, err := l.Reserve("eval", "m", 40, 50); err != nil {
		t.Fatal(err)
	}
	before := readLines(t, l)

	l.now = func() time.Time { return start.Add(181 * time.Second) }
	// 40 + 20 would break the $50 cap unless the orphan stops counting.
	if _, err := l.Reserve("eval", "m", 20, 50); err != nil {
		t.Fatalf("reserve after the orphan age: %v", err)
	}
	after := readLines(t, l)

	if len(after) != len(before)+2 {
		t.Fatalf("want a reclaim line and a reserve line appended, got %d -> %d lines", len(before), len(after))
	}
	for i, ln := range before {
		if after[i] != ln {
			t.Fatalf("line %d was rewritten:\n was %s\n now %s", i, ln, after[i])
		}
	}
	if !strings.Contains(after[len(before)], `"kind":"reclaim"`) || !strings.Contains(after[len(before)], `"released_usd":40`) {
		t.Fatalf("appended line is not a reclaim of the 40 USD reserve: %s", after[len(before)])
	}
	tot, err := l.MonthTotal(l.now())
	if err != nil {
		t.Fatal(err)
	}
	if tot.USD != 20 || tot.Open != 1 || tot.Reclaimed != 1 {
		t.Fatalf("total = %+v, want only the new 20 USD reserve counted and one reclaimed", tot)
	}
}

func TestReserveWithinOrphanAgeStillCounts(t *testing.T) {
	l := newL(t).WithOrphanAfter(180 * time.Second)
	start := l.now()
	if _, err := l.Reserve("eval", "m", 40, 50); err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return start.Add(180 * time.Second) } // exactly the age: not yet orphaned
	if _, err := l.Reserve("eval", "m", 20, 50); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v, want ErrCapExceeded while the reserve is within its age", err)
	}
	if n := len(readLines(t, l)); n != 1 {
		t.Fatalf("nothing may be appended while the reserve is within its age, got %d lines", n)
	}
}

func TestOrphanReclaimDisabledByDefault(t *testing.T) {
	l := newL(t)
	start := l.now()
	if _, err := l.Reserve("eval", "m", 40, 50); err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return start.Add(24 * time.Hour) }
	if _, err := l.Reserve("eval", "m", 20, 50); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v, want ErrCapExceeded: without an orphan age a reserve counts until the month ends", err)
	}
}

func TestSettledReserveIsNeverReclaimed(t *testing.T) {
	l := newL(t).WithOrphanAfter(time.Minute)
	start := l.now()
	r, err := l.Reserve("eval", "m", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(r, 10, 5, 0.25, false); err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return start.Add(time.Hour) }
	if _, err := l.Reserve("eval", "m", 1, 50); err != nil {
		t.Fatal(err)
	}
	for _, ln := range readLines(t, l) {
		if strings.Contains(ln, `"reclaim"`) {
			t.Fatalf("a settled reserve was reclaimed: %s", ln)
		}
	}
	if tot, _ := l.MonthTotal(l.now()); tot.USD != 1.25 || tot.Settled != 1 || tot.Reclaimed != 0 {
		t.Fatalf("total = %+v, want 0.25 settled + 1 open", tot)
	}
}

func TestLateSettleAfterReclaimCountsActualCost(t *testing.T) {
	l := newL(t).WithOrphanAfter(time.Minute)
	start := l.now()
	r, err := l.Reserve("eval", "m", 5, 50)
	if err != nil {
		t.Fatal(err)
	}
	l.now = func() time.Time { return start.Add(time.Hour) }
	if _, err := l.Reserve("eval", "m", 1, 50); err != nil {
		t.Fatal(err)
	}
	if err := l.Settle(r, 10, 5, 3, false); err != nil {
		t.Fatal(err)
	}
	tot, err := l.MonthTotal(l.now())
	if err != nil {
		t.Fatal(err)
	}
	if tot.USD != 4 || tot.Settled != 1 || tot.Open != 1 || tot.Reclaimed != 0 {
		t.Fatalf("total = %+v, want the late settle (3) counted plus the open 1", tot)
	}
}

func writeLedger(t *testing.T, l *Ledger, content string) string {
	t.Helper()
	file := l.file(l.now())
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestCorruptLedgerStillStopsSpendingAndWritesNothing(t *testing.T) {
	cases := map[string]string{
		"unparseable line":           "not json\n",
		"unknown kind":               `{"v":1,"id":"c_1","kind":"refund","ts":"2026-10-10T00:00:00Z","usd":1}` + "\n",
		"reclaim without a reserve":  `{"v":1,"id":"c_9","kind":"reclaim","ts":"2026-10-10T00:00:00Z","usd":0}` + "\n",
		"negative released":          `{"v":1,"id":"c_1","kind":"reserve","ts":"2026-10-10T00:00:00Z","usd":1}` + "\n" + `{"v":1,"id":"c_1","kind":"reclaim","ts":"2026-10-10T00:00:00Z","usd":0,"released_usd":-1}` + "\n",
		"open reserve with bad time": `{"v":1,"id":"c_1","kind":"reserve","ts":"yesterday","usd":1}` + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			l := newL(t).WithOrphanAfter(time.Minute)
			file := writeLedger(t, l, content)
			if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
				t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
			}
			if b, _ := os.ReadFile(file); string(b) != content {
				t.Fatalf("a refused reserve changed the ledger:\n%s", b)
			}
		})
	}
}

func TestCorruptLineBlocksReclaimOfOtherOrphans(t *testing.T) {
	l := newL(t).WithOrphanAfter(time.Minute)
	content := `{"v":1,"id":"c_1","kind":"reserve","ts":"2026-10-10T00:00:00Z","usd":1}` + "\n" + "garbage\n"
	file := writeLedger(t, l, content)
	if _, err := l.Reserve("eval", "m", 0.01, 50); !errors.Is(err, llm.ErrLedgerCorrupt) {
		t.Fatalf("err = %v, want ErrLedgerCorrupt", err)
	}
	if b, _ := os.ReadFile(file); string(b) != content {
		t.Fatalf("the old orphan was reclaimed from a corrupt ledger:\n%s", b)
	}
}

func TestSettleCacheRecordsCacheTokens(t *testing.T) {
	l := newL(t)
	r, err := l.Reserve("eval", "m", 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.SettleCache(r, 10, 5, 700, 300, 0.5, false); err != nil {
		t.Fatal(err)
	}
	last := readLines(t, l)[1]
	if !strings.Contains(last, `"cache_write":700`) || !strings.Contains(last, `"cache_read":300`) {
		t.Fatalf("settle line lacks the cache tokens: %s", last)
	}
	for _, c := range [][2]int{{-1, 0}, {0, -1}} {
		if err := l.SettleCache(r, 0, 0, c[0], c[1], 0.5, false); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Errorf("cache %v: err = %v, want ErrInvalidRequest", c, err)
		}
	}
}
