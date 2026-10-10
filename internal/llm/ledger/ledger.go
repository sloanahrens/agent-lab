// Package ledger is the append-only monthly spend ledger. Reserve atomically
// checks the month total plus the worst-case cost of a call against the cap
// and appends a reserve line; Settle records the actual cost once the call
// returns. One JSON object per line, one write per line, guarded by an flock
// on a sibling .lock file so separate processes are excluded too.
package ledger

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

type line struct {
	V        int     `json:"v"`
	ID       string  `json:"id"`
	Kind     string  `json:"kind"` // "reserve" | "settle"
	TS       string  `json:"ts"`
	Tag      string  `json:"tag,omitempty"`
	Model    string  `json:"model,omitempty"`
	In       int     `json:"in,omitempty"`
	Out      int     `json:"out,omitempty"`
	USD      float64 `json:"usd"`
	Unbilled bool    `json:"unbilled,omitempty"`
}

// Reservation identifies a reserved call so its settle line can be matched
// back to it. File is the month file the reserve line was appended to.
type Reservation struct{ ID, File string }

// Total is a month's spend: settled usd plus the worst-case usd of the
// reserves still open.
type Total struct {
	USD     float64
	Settled int
	Open    int
	OpenUSD float64
}

// Ledger is a handle on a ledger directory. now is a field so tests can pin
// the clock and drive month rollover.
type Ledger struct {
	dir      string
	lockWait time.Duration
	now      func() time.Time
}

// Open returns a Ledger rooted at dir. Ledger files live in dir/ledger.
func Open(dir string, lockWait time.Duration) *Ledger {
	return &Ledger{dir: dir, lockWait: lockWait, now: time.Now}
}

func (l *Ledger) file(t time.Time) string {
	return filepath.Join(l.dir, "ledger", t.UTC().Format("2006-01")+".jsonl")
}

// lock takes an exclusive flock on a sibling .lock file, polling until
// lockWait elapses, then returns ErrLedgerBusy. The returned func releases it.
func (l *Ledger) lock(file string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(l.lockWait)
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, llm.ErrLedgerBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (l *Ledger) append(file string, ln line) error {
	b, err := json.Marshal(ln)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n')) // one write call per line
	return err
}

// badUSD reports whether v cannot be a spend amount: NaN, an infinity, or
// negative. A negative amount in a ledger line would lower the month total, so
// it is treated exactly like an unparseable one.
func badUSD(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0) || v < 0
}

// sum reads file. A missing file is zero spend. Any line that does not parse,
// or that carries a negative or non-finite usd, fails closed with
// ErrLedgerCorrupt.
func sum(file string) (Total, error) {
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return Total{}, nil
	}
	if err != nil {
		return Total{}, err
	}
	defer f.Close()
	reserve := map[string]float64{}
	settled := map[string]float64{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		var ln line
		if err := json.Unmarshal(sc.Bytes(), &ln); err != nil || ln.ID == "" || (ln.Kind != "reserve" && ln.Kind != "settle") || badUSD(ln.USD) {
			return Total{}, fmt.Errorf("%w: %s line %d", llm.ErrLedgerCorrupt, file, n)
		}
		if ln.Kind == "reserve" {
			reserve[ln.ID] = ln.USD
		} else {
			settled[ln.ID] = ln.USD
		}
	}
	if err := sc.Err(); err != nil {
		return Total{}, err
	}
	var t Total
	for id, usd := range settled {
		t.USD += usd
		t.Settled++
		delete(reserve, id)
	}
	for _, usd := range reserve { // open reserves count at worst case
		t.USD += usd
		t.OpenUSD += usd
		t.Open++
	}
	return t, nil
}

// MonthTotal sums the file for t's UTC month.
func (l *Ledger) MonthTotal(t time.Time) (Total, error) { return sum(l.file(t)) }

func newID() string {
	var b [8]byte
	rand.Read(b[:])
	return "c_" + hex.EncodeToString(b[:])
}

// Reserve atomically checks the month's total plus worstUSD against capUSD
// and, if it fits, appends a reserve line while still holding the lock.
func (l *Ledger) Reserve(tag, model string, worstUSD, capUSD float64) (Reservation, error) {
	if badUSD(worstUSD) {
		return Reservation{}, fmt.Errorf("%w: worst case %v", llm.ErrInvalidRequest, worstUSD)
	}
	if math.IsNaN(capUSD) || math.IsInf(capUSD, 0) || capUSD <= 0 {
		return Reservation{}, fmt.Errorf("%w: cap %v", llm.ErrInvalidRequest, capUSD)
	}
	file := l.file(l.now())
	unlock, err := l.lock(file)
	if err != nil {
		return Reservation{}, err
	}
	defer unlock()
	t, err := sum(file)
	if err != nil {
		return Reservation{}, err
	}
	if t.USD+worstUSD > capUSD {
		return Reservation{}, fmt.Errorf("%w: month total %.4f + worst case %.4f > cap %.2f", llm.ErrCapExceeded, t.USD, worstUSD, capUSD)
	}
	r := Reservation{ID: newID(), File: file}
	err = l.append(file, line{V: 1, ID: r.ID, Kind: "reserve", TS: l.now().UTC().Format(time.RFC3339), Tag: tag, Model: model, USD: worstUSD})
	return r, err
}

// Settle records the actual cost for a reservation (usd 0 and unbilled for a
// call that was not billed). A negative or non-finite cost, or a negative
// token count, is refused before anything is written.
func (l *Ledger) Settle(r Reservation, in, out int, usd float64, unbilled bool) error {
	if badUSD(usd) || in < 0 || out < 0 {
		return fmt.Errorf("%w: settle in %d out %d usd %v", llm.ErrInvalidRequest, in, out, usd)
	}
	unlock, err := l.lock(r.File)
	if err != nil {
		return err
	}
	defer unlock()
	return l.append(r.File, line{V: 1, ID: r.ID, Kind: "settle", TS: l.now().UTC().Format(time.RFC3339), In: in, Out: out, USD: usd, Unbilled: unbilled})
}
