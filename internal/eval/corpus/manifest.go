// Package corpus selects landings for the om-review eval, builds verified
// seeded cases from them, and stores the result as a checked-in manifest.
package corpus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// ManifestVersion is the only manifest format this code reads.
const ManifestVersion = 1

// Kind says whether a case carries a seeded defect.
type Kind string

const (
	Seeded     Kind = "seeded"
	Unmodified Kind = "unmodified"
)

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// MutationRef records exactly one seeded edit so it can be re-applied byte for
// byte: replace Orig at byte Offset of File (as of the Landed commit) with New.
type MutationRef struct {
	Op     string `json:"op"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Offset int    `json:"offset"`
	Orig   string `json:"orig"`
	New    string `json:"new"`
	Seed   int64  `json:"seed"`
}

// Case is one review to run: the landing diff Base..Landed, with Mutation
// applied on top when Kind is Seeded.
type Case struct {
	ID       string       `json:"id"`
	Rig      string       `json:"rig"`
	Bead     string       `json:"bead"`
	Base     string       `json:"base"`
	Landed   string       `json:"landed"`
	Kind     Kind         `json:"kind"`
	Mutation *MutationRef `json:"mutation,omitempty"`
	Verified bool         `json:"verified"`
	Recorded string       `json:"recorded"`
	// ChainHalf marks an unmodified case whose landing is the first half of a
	// split chain, so a missing caller is by design.
	ChainHalf bool `json:"chain_half,omitempty"`
}

// Manifest is the checked-in corpus description.
type Manifest struct {
	Version      int    `json:"version"`
	Seed         int64  `json:"seed"`
	Repo         string `json:"repo"`
	LedgerSHA256 string `json:"ledger_sha256"`
	Cases        []Case `json:"cases"`
}

// Validate rejects a manifest the harness must not run.
func (m Manifest) Validate() error {
	if m.Version != ManifestVersion {
		return fmt.Errorf("corpus: manifest version %d, want %d", m.Version, ManifestVersion)
	}
	if len(m.Cases) == 0 {
		return fmt.Errorf("corpus: manifest has no cases")
	}
	seen := map[string]bool{}
	for i, c := range m.Cases {
		if !results.SafeName(c.ID) {
			return fmt.Errorf("corpus: case %d: unsafe id %q", i, c.ID)
		}
		if seen[c.ID] {
			return fmt.Errorf("corpus: duplicate case id %q", c.ID)
		}
		seen[c.ID] = true
		if c.Rig == "" || c.Bead == "" || c.Recorded == "" {
			return fmt.Errorf("corpus: case %s: rig, bead and recorded verdict are required", c.ID)
		}
		if !sha40.MatchString(c.Base) || !sha40.MatchString(c.Landed) {
			return fmt.Errorf("corpus: case %s: base and landed must be full 40-hex shas", c.ID)
		}
		switch c.Kind {
		case Seeded:
			mu := c.Mutation
			if mu == nil || mu.Op == "" || mu.File == "" || mu.Line < 1 || mu.Offset < 0 || mu.Orig == "" || mu.Orig == mu.New {
				return fmt.Errorf("corpus: case %s: a seeded case needs a complete mutation", c.ID)
			}
			if !c.Verified {
				return fmt.Errorf("corpus: case %s: seeded case is not verified", c.ID)
			}
			if c.ChainHalf {
				return fmt.Errorf("corpus: case %s: a seeded case cannot be a chain half", c.ID)
			}
		case Unmodified:
			if c.Mutation != nil {
				return fmt.Errorf("corpus: case %s: an unmodified case has a mutation", c.ID)
			}
		default:
			return fmt.Errorf("corpus: case %s: unknown kind %q", c.ID, c.Kind)
		}
	}
	return nil
}

// Counts returns the number of seeded and unmodified cases.
func (m Manifest) Counts() (seeded, unmodified int) {
	for _, c := range m.Cases {
		if c.Kind == Seeded {
			seeded++
		} else {
			unmodified++
		}
	}
	return
}

// Load reads and validates a manifest. Unknown fields are an error.
func Load(path string) (Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("corpus: %s: %w", path, err)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, fmt.Errorf("corpus: %s: %w", path, err)
	}
	return m, nil
}

// Save validates and writes a manifest atomically.
func Save(path string, m Manifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
