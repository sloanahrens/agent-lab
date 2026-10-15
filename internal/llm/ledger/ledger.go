// Package ledger is the append-only monthly spend ledger. Reserve atomically
// checks the month total plus the worst-case cost of a call against the cap
// and appends a reserve line; Settle records the actual cost once the call
// returns. A reserve left open past the orphan age (a timed-out call) is
// released by a reclaim line that Reserve appends; lines are never edited or
// removed. One JSON object per line, one write per line, guarded by an flock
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
	Kind     string  `json:"kind"` // "reserve" | "settle" | "reclaim"
	TS       string  `json:"ts"`
	Tag      string  `json:"tag,omitempty"`
	Model    string  `json:"model,omitempty"`
	In       int     `json:"in,omitempty"`
	Out      int     `json:"out,omitempty"`
	CacheIn  int     `json:"cache_write,omitempty"`
	CacheOut int     `json:"cache_read,omitempty"`
	USD      float64 `json:"usd"`
	Unbilled bool    `json:"unbilled,omitempty"`
	// Released is the worst-case usd of the reserve a reclaim line stopped
	// counting, kept so the audit trail shows what was let go.
	Released float64 `json:"released_usd,omitempty"`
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
	// Reclaimed counts reserves a reclaim line has stopped counting.
	Reclaimed int
}

// Ledger is a handle on a ledger directory. now is a field so tests can pin
// the clock and drive month rollover.
type Ledger struct {
	dir         string
	lockWait    time.Duration
	orphanAfter time.Duration
	now         func() time.Time
}

// Open returns a Ledger rooted at dir. Ledger files live in dir/ledger.
func Open(dir string, lockWait time.Duration) *Ledger {
	return &Ledger{dir: dir, lockWait: lockWait, now: time.Now}
}

// WithOrphanAfter makes Reserve reclaim any reserve that has been open longer
// than d with no settle. Zero, the default, never reclaims, so an open reserve
// counts at worst case until the month rolls over.
func (l *Ledger) WithOrphanAfter(d time.Duration) *Ledger {
	l.orphanAfter = d
	return l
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

// state is a ledger file reduced by id: the reserve lines, the settled usd,
// and the ids a reclaim line has released.
type state struct {
	reserve   map[string]line
	settled   map[string]float64
	reclaimed map[string]bool
}

// scan reads file. A missing file is empty. Any line that does not parse, or
// that carries a negative or non-finite usd, or a reclaim for an id with no
// reserve, fails closed with ErrLedgerCorrupt.
func scan(file string) (state, error) {
	s := state{reserve: map[string]line{}, settled: map[string]float64{}, reclaimed: map[string]bool{}}
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return state{}, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		var ln line
		if err := json.Unmarshal(sc.Bytes(), &ln); err != nil || ln.ID == "" || (ln.Kind != "reserve" && ln.Kind != "settle" && ln.Kind != "reclaim") || badUSD(ln.USD) || badUSD(ln.Released) {
			return state{}, fmt.Errorf("%w: %s line %d", llm.ErrLedgerCorrupt, file, n)
		}
		switch ln.Kind {
		case "reserve":
			s.reserve[ln.ID] = ln
		case "settle":
			s.settled[ln.ID] = ln.USD
		case "reclaim":
			if _, ok := s.reserve[ln.ID]; !ok {
				return state{}, fmt.Errorf("%w: %s line %d reclaims unknown reserve", llm.ErrLedgerCorrupt, file, n)
			}
			s.reclaimed[ln.ID] = true
		}
	}
	if err := sc.Err(); err != nil {
		return state{}, err
	}
	return s, nil
}

// total reduces s. A settle always counts, even one that arrives after its
// reserve was reclaimed, because it is the actual cost. Open reserves count at
// worst case; reclaimed ones do not.
func (s state) total() Total {
	var t Total
	for _, usd := range s.settled {
		t.USD += usd
		t.Settled++
	}
	for id, r := range s.reserve {
		if _, ok := s.settled[id]; ok {
			continue
		}
		if s.reclaimed[id] {
			t.Reclaimed++
			continue
		}
		t.USD += r.USD
		t.OpenUSD += r.USD
		t.Open++
	}
	return t
}

// sum reads file and reduces it to a Total.
func sum(file string) (Total, error) {
	s, err := scan(file)
	if err != nil {
		return Total{}, err
	}
	return s.total(), nil
}

// reclaimOrphans appends a reclaim line for every reserve in s that is still
// open and older than orphanAfter, and marks it reclaimed in s. It never
// edits an existing line. A reserve whose timestamp does not parse cannot be
// aged, so it fails closed. The caller holds the file lock.
func (l *Ledger) reclaimOrphans(file string, s state) error {
	if l.orphanAfter <= 0 {
		return nil
	}
	now := l.now()
	for id, r := range s.reserve {
		if _, ok := s.settled[id]; ok || s.reclaimed[id] {
			continue
		}
		ts, err := time.Parse(time.RFC3339, r.TS)
		if err != nil {
			return fmt.Errorf("%w: %s reserve %s has timestamp %q", llm.ErrLedgerCorrupt, file, id, r.TS)
		}
		if now.Sub(ts) <= l.orphanAfter {
			continue
		}
		if err := l.append(file, line{V: 1, ID: id, Kind: "reclaim", TS: now.UTC().Format(time.RFC3339), Tag: r.Tag, Model: r.Model, Released: r.USD}); err != nil {
			return err
		}
		s.reclaimed[id] = true
	}
	return nil
}

// MonthTotal sums the file for t's UTC month. It only reads: a reserve past
// its orphan age counts until the next Reserve appends its reclaim line.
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
	s, err := scan(file)
	if err != nil {
		return Reservation{}, err
	}
	if err := l.reclaimOrphans(file, s); err != nil {
		return Reservation{}, err
	}
	t := s.total()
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
	return l.SettleCache(r, in, out, 0, 0, usd, unbilled)
}

// SettleCache is Settle for a call that also billed cache-write and cache-read
// input tokens; usd is the total cost including them.
func (l *Ledger) SettleCache(r Reservation, in, out, cacheWrite, cacheRead int, usd float64, unbilled bool) error {
	if badUSD(usd) || in < 0 || out < 0 || cacheWrite < 0 || cacheRead < 0 {
		return fmt.Errorf("%w: settle in %d out %d cache %d/%d usd %v", llm.ErrInvalidRequest, in, out, cacheWrite, cacheRead, usd)
	}
	unlock, err := l.lock(r.File)
	if err != nil {
		return err
	}
	defer unlock()
	return l.append(r.File, line{V: 1, ID: r.ID, Kind: "settle", TS: l.now().UTC().Format(time.RFC3339), In: in, Out: out, CacheIn: cacheWrite, CacheOut: cacheRead, USD: usd, Unbilled: unbilled})
}
