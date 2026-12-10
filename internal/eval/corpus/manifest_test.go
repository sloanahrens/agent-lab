package corpus

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func good() Manifest {
	return Manifest{Version: 1, Seed: 7, Repo: "gastown", LedgerSHA256: "x", Cases: []Case{
		{ID: "gt-1-seeded", Rig: "gastown", Bead: "gt-1", Base: shaA, Landed: shaB, Kind: Seeded, Verified: true, Recorded: "approve",
			Mutation: &MutationRef{Op: "invert-cond", File: "a.go", Line: 5, Offset: 40, Orig: "==", New: "!=", Seed: 7}},
		{ID: "gt-2-unmodified", Rig: "gastown", Bead: "gt-2", Base: shaA, Landed: shaB, Kind: Unmodified, Recorded: "approve"},
	}}
}

func TestValidateAcceptsGood(t *testing.T) {
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	s, u := good().Counts()
	if s != 1 || u != 1 {
		t.Fatalf("counts %d %d", s, u)
	}
	t.Run("unmodified chain half", func(t *testing.T) {
		t.Parallel()
		m := good()
		m.Cases[1].ChainHalf = true
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Manifest){
		"version":         func(m *Manifest) { m.Version = 2 },
		"empty":           func(m *Manifest) { m.Cases = nil },
		"unsafe id":       func(m *Manifest) { m.Cases[0].ID = "../x" },
		"duplicate id":    func(m *Manifest) { m.Cases[1].ID = m.Cases[0].ID },
		"short sha":       func(m *Manifest) { m.Cases[0].Base = "abc123" },
		"no mutation":     func(m *Manifest) { m.Cases[0].Mutation = nil },
		"unverified":      func(m *Manifest) { m.Cases[0].Verified = false },
		"noop mutation":   func(m *Manifest) { m.Cases[0].Mutation.New = m.Cases[0].Mutation.Orig },
		"unmod + mutated": func(m *Manifest) { m.Cases[1].Mutation = m.Cases[0].Mutation },
		"unknown kind":    func(m *Manifest) { m.Cases[1].Kind = "weird" },
		"no recorded":     func(m *Manifest) { m.Cases[1].Recorded = "" },
	}
	for name, mut := range cases {
		m := good()
		mut(&m)
		if m.Validate() == nil {
			t.Errorf("%s: validated", name)
		}
	}
	t.Run("seeded chain half", func(t *testing.T) {
		t.Parallel()
		m := good()
		m.Cases[0].ChainHalf = true
		if err := m.Validate(); err == nil || err.Error() != "corpus: case gt-1-seeded: a seeded case cannot be a chain half" {
			t.Fatalf("got %v", err)
		}
	})
}

func TestSaveLoadRoundTripAndCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "manifest.json")
	if err := Save(p, good()); err != nil {
		t.Fatal(err)
	}
	m, err := Load(p)
	if err != nil || len(m.Cases) != 2 {
		t.Fatalf("got %+v %v", m, err)
	}
	if err := os.WriteFile(p, []byte(`{"version":1,"bogus":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("unknown field must fail, got %v", err)
	}
	if err := Save(p, Manifest{}); err == nil {
		t.Fatal("saving an invalid manifest must fail")
	}
	for _, tc := range []struct {
		name string
		half bool
	}{
		{"chain half", true},
		{"no chain half", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := good()
			m.Cases[1].ChainHalf = tc.half
			p := filepath.Join(t.TempDir(), "manifest.json")
			if err := Save(p, m); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			want := "chain_half"
			if tc.half {
				want = `"chain_half": true`
			}
			if bytes.Contains(b, []byte(want)) != tc.half {
				t.Fatalf("chain_half in %s: %s", p, b)
			}
			got, err := Load(p)
			if err != nil || got.Cases[1].ChainHalf != tc.half {
				t.Fatalf("flag not kept: %+v %v", got.Cases[1], err)
			}
		})
	}
}
