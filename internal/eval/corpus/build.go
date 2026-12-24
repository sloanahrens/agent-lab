package corpus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

// BuildOptions controls Build. Spare is how many extra seeded landings to
// over-select so landings without a verifiable mutant can be replaced (0 means
// Seeded/2); MaxTries is how many mutation candidates are tried per landing
// (0 means 5); MaxPerOp, when above 0, is the most seeded cases one mutation
// operation may contribute (0 means no cap; a negative value is an error).
// SkipOps names untried mutation operations (nil means none). MinLandedAt is an
// RFC 3339 cutoff: rows landed before it, and rows whose
// landed_at does not parse, are dropped before selection (empty means no
// cutoff). Progress names a JSON-lines file of decisions Build reuses and appends.
type BuildOptions struct {
	Repo, Rig, Scratch, LedgerSHA256 string
	MinLandedAt, Progress            string
	Seed                             int64
	Seeded, Unmodified, MinGoAdded   int
	Spare                            int
	MaxTries                         int
	MaxPerOp                         int
	SkipOps                          []mutate.Op
	Verify                           VerifyOptions
	VerifyExec                       execx.Exec // runs the Verify command; nil means the Exec passed to Build
	Log                              func(format string, args ...any)
}

// Build selects landings from rows and returns the manifest: Seeded cases whose
// mutant passed verification, then Unmodified cases; only o.Progress is written.
// With MaxPerOp above 0 it logs one capped-skips count after the seeded loop.
func Build(ctx context.Context, x execx.Exec, o BuildOptions, rows []LedgerRow) (Manifest, error) {
	switch {
	case o.Repo == "" || o.Rig == "" || o.Scratch == "":
		return Manifest{}, errors.New("corpus: build: Repo, Rig and Scratch are required")
	case o.LedgerSHA256 == "":
		return Manifest{}, errors.New("corpus: build: LedgerSHA256 is required")
	case o.Seeded < 1 || o.Unmodified < 1 || o.MinGoAdded < 1 || o.Spare < 0 || o.MaxTries < 0:
		return Manifest{}, errors.New("corpus: build: Seeded, Unmodified and MinGoAdded must be >= 1; Spare and MaxTries >= 0")
	case o.MaxPerOp < 0:
		return Manifest{}, errors.New("corpus: build: MaxPerOp must be >= 0")
	}
	if o.Spare == 0 {
		o.Spare = o.Seeded / 2
	}
	if o.MaxTries == 0 {
		o.MaxTries = 5
	}
	if o.VerifyExec == nil {
		o.VerifyExec = x
	}
	logf := o.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if err := checkVerify(o.Verify); err != nil {
		return Manifest{}, err
	}
	var decided map[string]ProgressEntry
	if o.Progress != "" {
		var err error
		if decided, err = LoadProgress(o.Progress, ProgressKey{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, MinLandedAt: o.MinLandedAt, VerifySHA256: verifySettingsSHA256(o)}); err != nil {
			return Manifest{}, err
		}
	}
	rows, err := sinceCutoff(o.MinLandedAt, rows, logf)
	if err != nil {
		return Manifest{}, err
	}
	seeded, unmod, err := Select(ctx, x, SelectOptions{Repo: o.Repo, Rig: o.Rig, Seed: o.Seed,
		Seeded: o.Seeded + o.Spare, Unmodified: o.Unmodified, MinGoAdded: o.MinGoAdded}, rows)
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{Version: ManifestVersion, Seed: o.Seed, Repo: o.Rig, LedgerSHA256: o.LedgerSHA256}
	kept := keptFor(decided, seeded)
	cappedSkips := 0
	for i, l := range seeded {
		if len(m.Cases) == o.Seeded {
			break
		}
		c, ok, err := seedLanding(ctx, x, o, decided, kept, i, l, &cappedSkips, logf)
		if err != nil {
			return Manifest{}, err
		}
		if !ok {
			continue
		}
		m.Cases = append(m.Cases, c)
		if _, reused := decided[l.Row.LandedCommit]; !reused && c.Mutation != nil {
			kept[mutate.Op(c.Mutation.Op)]++
		}
	}
	if o.MaxPerOp > 0 {
		logf("capped skips: %d", cappedSkips)
	}
	if len(m.Cases) < o.Seeded {
		return Manifest{}, fmt.Errorf("corpus: build: only %d of %d seeded cases verified after using all %d selected landings",
			len(m.Cases), o.Seeded, len(seeded))
	}
	for _, l := range unmod {
		c := landingCase(o, l)
		c.ID, c.Kind = l.Row.Bead+"-unmodified", Unmodified
		m.Cases = append(m.Cases, c)
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// ParseCutoff parses a min_landed_at value. ok is false for the empty string,
// which means no cutoff.
func ParseCutoff(s string) (t time.Time, ok bool, err error) {
	if s == "" {
		return time.Time{}, false, nil
	}
	t, err = time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("corpus: min_landed_at %q is not an RFC 3339 time: %w", s, err)
	}
	return t, true, nil
}

// sinceCutoff drops the rows landed before min. A row landed exactly at min is
// kept; a row whose landed_at does not parse is dropped, since it cannot be
// shown to be recent enough.
func sinceCutoff(min string, rows []LedgerRow, logf func(string, ...any)) ([]LedgerRow, error) {
	cut, ok, err := ParseCutoff(min)
	if err != nil || !ok {
		return rows, err
	}
	kept := make([]LedgerRow, 0, len(rows))
	early, unparsable := 0, 0
	for _, r := range rows {
		at, err := time.Parse(time.RFC3339, r.LandedAt)
		switch {
		case err != nil:
			unparsable++
		case at.Before(cut):
			early++
		default:
			kept = append(kept, r)
		}
	}
	logf("min_landed_at %s: dropped %d landings before it and %d with an unparsable landed_at, kept %d", min, early, unparsable, len(kept))
	return kept, nil
}

func checkVerify(v VerifyOptions) error {
	if len(v.Cmd) == 0 || v.Home == "" || v.Timeout <= 0 {
		return errors.New("corpus: build: Verify needs Cmd, Home and a positive Timeout")
	}
	return nil
}

func landingCase(o BuildOptions, l Landing) Case {
	return Case{Rig: o.Rig, Bead: l.Row.Bead, Base: l.Base, Landed: l.Row.LandedCommit, Recorded: l.Row.OmVerdict}
}

// verifyBase verifies landing l's unmodified commit once, as the Unmodified
// case <bead>-base, so a landing whose base fails is dropped before any mutant.
func verifyBase(ctx context.Context, x execx.Exec, o BuildOptions, l Landing) error {
	c := landingCase(o, l)
	c.ID, c.Kind = l.Row.Bead+"-base", Unmodified
	return verifyCase(ctx, x, o, c)
}

// record appends l's decision to o.Progress (c kept, reason drop) when set.
func record(o BuildOptions, l Landing, c *Case, reason string) error {
	if o.Progress == "" {
		return nil
	}
	return AppendProgress(o.Progress, ProgressEntry{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, MinLandedAt: o.MinLandedAt, VerifySHA256: verifySettingsSHA256(o), LandedCommit: l.Row.LandedCommit, Bead: l.Row.Bead, Case: c, Reason: reason})
}

// verifySettingsSHA256 fingerprints the settings that decide a landing's kept
// mutant: the verify command, skip_ops and max_per_op. A progress file written
// under other settings is refused rather than reused.
func verifySettingsSHA256(o BuildOptions) string {
	ops := make([]string, len(o.SkipOps))
	for i, op := range o.SkipOps {
		ops[i] = string(op)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("cmd=%q skip_ops=%q max_per_op=%d", o.Verify.Cmd, ops, o.MaxPerOp)))
	return hex.EncodeToString(sum[:])
}

// keptFor counts per operation the kept cases the progress file holds for the
// selected seeded landings, wherever they sit, so a new landing is held back.
func keptFor(decided map[string]ProgressEntry, seeded []Landing) map[mutate.Op]int {
	kept := map[mutate.Op]int{}
	for _, l := range seeded {
		if p, ok := decided[l.Row.LandedCommit]; ok && p.Case != nil && p.Reason == "" && p.Case.Mutation != nil {
			kept[mutate.Op(p.Case.Mutation.Op)]++
		}
	}
	return kept
}

// seedLanding verifies l's base, then tries candidates until one passes; ok is
// false and the drop logged if the base or every mutant failed. kept counts the
// cases the run holds per operation, reused ones included. MaxPerOp above 0
// narrows the candidates to what QuotaFilter allows before the base run, and a
// non-empty list it empties is skipped without a record and with no base check,
// incrementing cappedSkips. o.SkipOps is removed on both paths; above 0 a
// non-empty list it empties is skipped with no base check, not a capped skip.
// A decision is reused or recorded.
func seedLanding(ctx context.Context, x execx.Exec, o BuildOptions, decided map[string]ProgressEntry, kept map[mutate.Op]int, i int, l Landing, cappedSkips *int, logf func(string, ...any)) (Case, bool, error) {
	if prev, ok := decided[l.Row.LandedCommit]; ok {
		switch {
		case prev.Case != nil && prev.Reason == "":
			return *prev.Case, true, nil
		case prev.Case == nil && prev.Reason != "":
			logf("reusing drop of %s: %s", l.Row.Bead, prev.Reason)
			return Case{}, false, nil
		default:
			return Case{}, false, fmt.Errorf("corpus: progress %s: entry for %s does not hold exactly one decision", o.Progress, l.Row.LandedCommit)
		}
	}
	var remaining []mutate.Mutant
	if o.MaxPerOp > 0 {
		var err error
		if remaining, err = candidatesFor(ctx, x, o, l); err != nil {
			return Case{}, false, err
		}
		// A landing with no candidate at all falls through to the base run and the
		// drop below; only a non-empty list the cap or skip_ops empties is
		// skipped, so a later cap can retry it.
		hadCandidates := len(remaining) > 0
		remaining = SkipOps(remaining, o.SkipOps)
		if hadCandidates && len(remaining) == 0 {
			// This skip is skip_ops's, not the quota's: cappedSkips is left alone.
			logf("skipping %s: every mutant is on skip_ops, no base check run", l.Row.Bead)
			return Case{}, false, nil
		}
		if len(remaining) > 0 {
			if remaining, err = QuotaFilter(remaining, kept, o.MaxPerOp); err != nil {
				return Case{}, false, err
			}
			if len(remaining) == 0 {
				logf("skipping %s: capped by MaxPerOp %d, no base check run", l.Row.Bead, o.MaxPerOp)
				*cappedSkips++
				return Case{}, false, nil
			}
		}
	}
	if err := verifyBase(ctx, x, o, l); err != nil {
		if !errors.Is(err, ErrVerifyFailed) {
			return Case{}, false, err
		}
		logf("dropping %s: base failed: %v", l.Row.Bead, err)
		return Case{}, false, record(o, l, nil, "base failed")
	}
	if o.MaxPerOp <= 0 {
		var err error
		if remaining, err = candidatesFor(ctx, x, o, l); err != nil {
			return Case{}, false, err
		}
		remaining = SkipOps(remaining, o.SkipOps)
	}
	seed := o.Seed + int64(i)
	for try := 0; try < o.MaxTries; try++ {
		pick, ok := mutate.Choose(remaining, seed)
		if !ok {
			break
		}
		for j, r := range remaining {
			if r.File == pick.File && r.Offset == pick.Offset && r.Op == pick.Op {
				remaining = append(remaining[:j:j], remaining[j+1:]...)
				break
			}
		}
		c := landingCase(o, l)
		c.ID, c.Kind = l.Row.Bead+"-seeded", Seeded
		c.Mutation = &MutationRef{Op: string(pick.Op), File: pick.File, Line: pick.Line, Offset: pick.Offset, Orig: pick.Orig, New: pick.New, Seed: seed}
		err := verifyCase(ctx, x, o, c)
		if err == nil {
			c.Verified = true
			if err := record(o, l, &c, ""); err != nil {
				return Case{}, false, err
			}
			return c, true, nil
		}
		if !errors.Is(err, ErrVerifyFailed) {
			return Case{}, false, err
		}
		logf("%s: %s at %s:%d rejected: %v", l.Row.Bead, pick.Op, pick.File, pick.Line, err)
	}
	logf("dropping %s: no mutant passed verification", l.Row.Bead)
	return Case{}, false, record(o, l, nil, "no mutant passed")
}

func verifyCase(ctx context.Context, x execx.Exec, o BuildOptions, c Case) error {
	co, cleanup, err := Materialize(ctx, x, o.Repo, o.Scratch, c)
	if err != nil {
		return err
	}
	verr := Verify(ctx, o.VerifyExec, co, o.Verify)
	if cerr := cleanup(); cerr != nil && verr == nil {
		return cerr
	}
	return verr
}

// candidatesFor lists every mutant of the Go lines l added, files ascending
// then by offset.
func candidatesFor(ctx context.Context, x execx.Exec, o BuildOptions, l Landing) ([]mutate.Mutant, error) {
	files, err := ChangedGoFiles(ctx, x, o.Repo, l.Base, l.Row.LandedCommit)
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(a, b int) bool { return files[a].Path < files[b].Path })
	var all []mutate.Mutant
	for _, f := range files {
		if f.Added == 0 {
			continue
		}
		ranges, err := AddedRanges(ctx, x, o.Repo, l.Base, l.Row.LandedCommit, f.Path)
		if err != nil {
			return nil, err
		}
		src, err := gitOut(ctx, x, o.Repo, "show", l.Row.LandedCommit+":"+f.Path)
		if err != nil {
			return nil, err
		}
		cs, err := mutate.Candidates(f.Path, []byte(src), ranges)
		if err != nil {
			return nil, fmt.Errorf("corpus: %s: %w", f.Path, err)
		}
		all = append(all, cs...)
	}
	return all, nil
}
