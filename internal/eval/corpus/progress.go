package corpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// ProgressEntry is what the build decided for one landing: the Case kept, or
// a Reason for a drop (Case is then absent).
type ProgressEntry struct {
	Rig          string `json:"rig"`
	Seed         int64  `json:"seed"`
	LedgerSHA256 string `json:"ledger_sha256"`
	MinLandedAt  string `json:"min_landed_at"`
	VerifySHA256 string `json:"verify_sha256"`
	LandedCommit string `json:"landed_commit"`
	Bead         string `json:"bead"`
	Case         *Case  `json:"case,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// AppendProgress appends e to path as one JSON line, creating the file with
// mode 0600 when absent. The line is synced before AppendProgress returns.
// Errors are *os.PathError values, so they name path.
func AppendProgress(path string, e ProgressEntry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("corpus: progress %s: encode: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// ProgressKey identifies one run's decisions: rig, seed, ledger, cutoff and the
// verify settings (verifySettingsSHA256).
type ProgressKey struct {
	Rig          string
	Seed         int64
	LedgerSHA256 string
	MinLandedAt  string
	VerifySHA256 string
}

// LoadProgress returns the decisions AppendProgress recorded, keyed by landed
// commit. An absent file is an empty map; a cut-off final line (no newline) is
// ignored and truncated. A bad line or differing key errors, naming path and line.
func LoadProgress(path string, want ProgressKey) (map[string]ProgressEntry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]ProgressEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("corpus: read progress %s: %w", path, err)
	}
	end := len(b)
	if end > 0 && b[end-1] != '\n' {
		end = bytes.LastIndexByte(b, '\n') + 1
		if err := os.Truncate(path, int64(end)); err != nil {
			return nil, fmt.Errorf("corpus: truncate progress %s: %w", path, err)
		}
	}
	out := map[string]ProgressEntry{}
	for n, line := range strings.Split(string(b[:end]), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		var e ProgressEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("corpus: progress %s line %d: %w", path, n+1, err)
		}
		if e.Rig != want.Rig || e.Seed != want.Seed || e.LedgerSHA256 != want.LedgerSHA256 || e.MinLandedAt != want.MinLandedAt || e.VerifySHA256 != want.VerifySHA256 {
			return nil, fmt.Errorf("corpus: progress %s line %d: entry belongs to a different run", path, n+1)
		}
		out[e.LandedCommit] = e
	}
	return out, nil
}
