package corpus

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
)

func sha(c byte) string { return strings.Repeat(string(c), 40) }

// baseOf derives a fake base sha from a landed sha.
func baseOf(l string) string { return "b" + l[1:] }

// selFake answers rev-parse and numstat. added maps landed sha to Go lines
// added; a landed sha absent from added is unreachable.
func selFake(added map[string]int) *execx.Fake {
	return &execx.Fake{Handler: func(c execx.Call) (execx.Output, error) {
		a := c.Args // -C repo ...
		switch a[2] {
		case "rev-parse":
			l := strings.TrimSuffix(a[3], "^1")
			if _, ok := added[l]; !ok {
				return execx.Output{Exit: 128}, nil
			}
			return execx.Output{Stdout: []byte(baseOf(l) + "\n")}, nil
		case "diff":
			l := a[len(a)-1]
			return execx.Output{Stdout: []byte(fmt.Sprintf("%d\t0\tx.go\n99\t0\tx_test.go\n", added[l]))}, nil
		}
		return execx.Output{Exit: 1}, nil
	}}
}

func row(bead string, c byte, month string) LedgerRow {
	return LedgerRow{Bead: bead, Rig: "demo", LandedCommit: sha(c), GateResult: "pass (ci)", OmVerdict: "approve", LandedAt: month + "-05T00:00:00Z"}
}

func beads(ls []Landing) []string {
	var o []string
	for _, l := range ls {
		o = append(o, l.Row.Bead)
	}
	return o
}

func allAdded(rows []LedgerRow, n int) map[string]int {
	m := map[string]int{}
	for _, r := range rows {
		m[r.LandedCommit] = n
	}
	return m
}

func opts(s, u, min int) SelectOptions {
	return SelectOptions{Repo: "/r", Rig: "demo", Seed: 7, Seeded: s, Unmodified: u, MinGoAdded: min}
}

func TestSelectRoundRobinAcrossMonths(t *testing.T) {
	rows := []LedgerRow{
		row("a1", 'a', "2026-08"), row("a2", 'b', "2026-08"), row("a3", 'c', "2026-08"),
		row("b1", 'd', "2026-09"), row("b2", 'e', "2026-09"),
		row("c1", 'f', "2026-10"),
	}
	s, u, err := Select(context.Background(), selFake(allAdded(rows, 10)), opts(2, 2, 5), rows)
	if err != nil {
		t.Fatal(err)
	}
	// round 1 visits one row per month ascending: seeded = months 08, 09;
	// unmodified starts at month 10.
	if got := beads(s); got[0][0] != 'a' || got[1][0] != 'b' {
		t.Fatalf("seeded %v", got)
	}
	if got := beads(u); got[0][0] != 'c' {
		t.Fatalf("unmodified %v", got)
	}
	for _, l := range append(append([]Landing{}, s...), u...) {
		if l.Base != baseOf(l.Row.LandedCommit) || l.GoAdded != 10 {
			t.Fatalf("bad landing %+v", l)
		}
	}
}

func TestSelectFiltersAndSkips(t *testing.T) {
	good := row("g", 'a', "2026-09")
	bad := []LedgerRow{
		func() LedgerRow { r := row("w", 'b', "2026-09"); r.Rig = "other"; return r }(),
		func() LedgerRow { r := row("v", 'c', "2026-09"); r.OmVerdict = "skipped"; return r }(),
		func() LedgerRow { r := row("f", 'd', "2026-09"); r.GateResult = "fail (ci)"; return r }(),
		func() LedgerRow { r := row("s", 'e', "2026-09"); r.LandedCommit = "abc"; return r }(),
		row("g", 'f', "2026-09"), // duplicate bead, first wins
		row("unreach", '0', "2026-09"),
		row("small", '2', "2026-09"),
	}
	rows := append([]LedgerRow{good}, bad...)
	added := map[string]int{sha('a'): 8, sha('f'): 8, sha('2'): 1, sha('b'): 8, sha('c'): 8, sha('d'): 8}
	s, u, err := Select(context.Background(), selFake(added), opts(1, 0+1, 5), append(rows, row("z", '3', "2026-09")))
	if err == nil {
		t.Fatalf("only one eligible landing; want insufficient error, got %v %v", s, u)
	}
	added[sha('3')] = 6
	s, u, err = Select(context.Background(), selFake(added), opts(1, 1, 5), append(rows, row("z", '3', "2026-09")))
	if err != nil {
		t.Fatal(err)
	}
	all := append(beads(s), beads(u)...)
	if len(all) != 2 || !(contains(all, "g") && contains(all, "z")) {
		t.Fatalf("got %v", all)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestSelectLazyStopsEarly(t *testing.T) {
	var rows []LedgerRow
	for i := 0; i < 20; i++ {
		rows = append(rows, rowN(fmt.Sprintf("r%02d", i), i, "2026-09"))
	}
	f := selFake(allAdded(rows, 9))
	if _, _, err := Select(context.Background(), f, opts(2, 1, 1), rows); err != nil {
		t.Fatal(err)
	}
	if n := len(f.Calls()); n != 6 {
		t.Fatalf("want 6 git calls for 3 landings, got %d", n)
	}
}

func TestSelectDeterministicAndDisjoint(t *testing.T) {
	var rows []LedgerRow
	for i := 0; i < 12; i++ {
		rows = append(rows, rowN(fmt.Sprintf("r%02d", i), i, fmt.Sprintf("2026-0%d", 1+i%3)))
	}
	run := func(seed int64) ([]string, []string) {
		o := opts(3, 3, 1)
		o.Seed = seed
		s, u, err := Select(context.Background(), selFake(allAdded(rows, 4)), o, rows)
		if err != nil {
			t.Fatal(err)
		}
		return beads(s), beads(u)
	}
	s1, u1 := run(1)
	s2, u2 := run(1)
	if !reflect.DeepEqual(s1, s2) || !reflect.DeepEqual(u1, u2) {
		t.Fatal("not deterministic")
	}
	for _, b := range s1 {
		if contains(u1, b) {
			t.Fatalf("not disjoint: %s", b)
		}
	}
	differs := false
	for seed := int64(2); seed < 12 && !differs; seed++ {
		s3, _ := run(seed)
		differs = !reflect.DeepEqual(s1, s3)
	}
	if !differs {
		t.Fatal("seed has no effect")
	}
	// input order must not matter
	rev := make([]LedgerRow, len(rows))
	for i, r := range rows {
		rev[len(rows)-1-i] = r
	}
	o := opts(3, 3, 1)
	o.Seed = 1
	s4, _, _ := Select(context.Background(), selFake(allAdded(rows, 4)), o, rev)
	if !reflect.DeepEqual(beads(s4), s1) {
		t.Fatal("depends on input order")
	}
}

func TestSelectInvalidOptions(t *testing.T) {
	rows := []LedgerRow{row("a", 'a', "2026-09")}
	f := selFake(allAdded(rows, 5))
	bad := []SelectOptions{opts(0, 1, 1), opts(1, 0, 1), opts(1, 1, 0), {Rig: "demo", Seeded: 1, Unmodified: 1, MinGoAdded: 1}, {Repo: "/r", Seeded: 1, Unmodified: 1, MinGoAdded: 1}}
	for i, o := range bad {
		if _, _, err := Select(context.Background(), f, o, rows); err == nil {
			t.Fatalf("case %d: want error", i)
		}
	}
	if len(f.Calls()) != 0 {
		t.Fatal("must not run git on invalid options")
	}
}

func rowN(bead string, i int, month string) LedgerRow {
	r := row(bead, 'a', month)
	r.LandedCommit = fmt.Sprintf("%040x", 0xabc000+i)
	return r
}
