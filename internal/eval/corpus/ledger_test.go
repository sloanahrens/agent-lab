package corpus

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadLedgerGood(t *testing.T) {
	rows, sum, err := ReadLedger("testdata/ledger.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 rows (blank line skipped), got %d", len(rows))
	}
	r := rows[0]
	if r.Bead != "x-1" || r.Rig != "demo" || r.Head != "h1" || r.Base != "b0" ||
		r.LandedCommit != strings.Repeat("1", 40) || r.GateResult != "pass (ci exit 0 31s)" ||
		r.OmVerdict != "approve" || r.OmScore != 0.9 || r.LandedAt != "2026-09-30T04:00:14Z" {
		t.Fatalf("bad row: %+v", r)
	}
	b, _ := os.ReadFile("testdata/ledger.jsonl")
	h := sha256.Sum256(b)
	if sum != hex.EncodeToString(h[:]) {
		t.Fatalf("sha mismatch: %s", sum)
	}
	_, sum2, _ := ReadLedger("testdata/ledger.jsonl")
	if sum != sum2 {
		t.Fatal("sha not stable")
	}
}

func TestReadLedgerMalformedNamesLine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l.jsonl")
	os.WriteFile(p, []byte("{\"bead\":\"a\"}\n\n{not json}\n"), 0o644)
	_, _, err := ReadLedger(p)
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("want error naming line 3, got %v", err)
	}
}

func TestReadLedgerMissingFile(t *testing.T) {
	if _, _, err := ReadLedger(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("want error")
	}
}
