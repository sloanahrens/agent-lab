package corpus

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
)

// LedgerRow is the part of a landing-ledger line the eval uses. The ledger
// carries more fields; they are ignored.
type LedgerRow struct {
	Bead         string  `json:"bead"`
	Rig          string  `json:"rig"`
	Head         string  `json:"head"`
	Base         string  `json:"base"`
	LandedCommit string  `json:"landed_commit"`
	GateResult   string  `json:"gate_result"`
	OmVerdict    string  `json:"om_verdict"`
	OmScore      float64 `json:"om_score"`
	LandedAt     string  `json:"landed_at"`
}

// ReadLedger parses a JSONL landing ledger. It returns the rows and the hex
// sha256 of the file bytes. Blank lines are skipped; a malformed line is an
// error naming its line number.
func ReadLedger(path string) ([]LedgerRow, string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("corpus: read ledger: %w", err)
	}
	sum := sha256.Sum256(b)
	var rows []LedgerRow
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), len(b)+1)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r LedgerRow
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, "", fmt.Errorf("corpus: ledger %s line %d: %w", path, n, err)
		}
		rows = append(rows, r)
	}
	if err := sc.Err(); err != nil {
		return nil, "", fmt.Errorf("corpus: scan ledger: %w", err)
	}
	return rows, hex.EncodeToString(sum[:]), nil
}
