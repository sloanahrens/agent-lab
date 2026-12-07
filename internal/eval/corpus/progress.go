package corpus

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// ProgressEntry is what the build decided for one landing: the Case kept, or
// a Reason for a drop (Case is then absent).
type ProgressEntry struct {
	Rig          string `json:"rig"`
	Seed         int64  `json:"seed"`
	LedgerSHA256 string `json:"ledger_sha256"`
	MinLandedAt  string `json:"min_landed_at"`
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
