package corpus

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
)

// Landing is a ledger row resolved against the repo. Base is the full sha of
// LandedCommit^1; GoAdded counts non-test Go lines the landing added.
type Landing struct {
	Row     LedgerRow
	Base    string
	GoAdded int
}

// SelectOptions controls Select. Seeded and Unmodified are how many landings
// each set needs; MinGoAdded is the least non-test Go lines a landing must add.
type SelectOptions struct {
	Repo, Rig                      string
	Seed                           int64
	Seeded, Unmodified, MinGoAdded int
}

// Select picks disjoint seeded and unmodified landings from the ledger rows,
// spread across landing months and reproducible for a given seed. Git is
// consulted lazily, only until both sets are full.
func Select(ctx context.Context, x execx.Exec, o SelectOptions, rows []LedgerRow) (seeded, unmodified []Landing, err error) {
	switch {
	case o.Repo == "" || o.Rig == "":
		return nil, nil, fmt.Errorf("corpus: select: Repo and Rig are required")
	case o.Seeded < 1 || o.Unmodified < 1 || o.MinGoAdded < 1:
		return nil, nil, fmt.Errorf("corpus: select: Seeded, Unmodified and MinGoAdded must be >= 1")
	}
	byMonth := map[string][]LedgerRow{}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Rig != o.Rig || r.OmVerdict != "approve" || !strings.HasPrefix(r.GateResult, "pass") ||
			!sha40.MatchString(r.LandedCommit) || len(r.LandedAt) < 7 || seen[r.Bead] {
			continue
		}
		seen[r.Bead] = true
		m := r.LandedAt[:7]
		byMonth[m] = append(byMonth[m], r)
	}
	months := make([]string, 0, len(byMonth))
	for m := range byMonth {
		months = append(months, m)
	}
	sort.Strings(months)
	rng := rand.New(rand.NewSource(o.Seed))
	longest := 0
	for _, m := range months {
		l := byMonth[m]
		sort.Slice(l, func(i, j int) bool { return l[i].Bead < l[j].Bead })
		rng.Shuffle(len(l), func(i, j int) { l[i], l[j] = l[j], l[i] })
		longest = max(longest, len(l))
	}
	for i := 0; i < longest; i++ {
		for _, m := range months {
			if i >= len(byMonth[m]) {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, fmt.Errorf("corpus: select: %w", err)
			}
			l, ok, err := resolve(ctx, x, o, byMonth[m][i])
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
			if len(seeded) < o.Seeded {
				seeded = append(seeded, l)
			} else {
				unmodified = append(unmodified, l)
			}
			if len(seeded) == o.Seeded && len(unmodified) == o.Unmodified {
				return seeded, unmodified, nil
			}
		}
	}
	return nil, nil, fmt.Errorf("corpus: select: only %d of %d seeded and %d of %d unmodified landings qualify",
		len(seeded), o.Seeded, len(unmodified), o.Unmodified)
}

// resolve returns the landing for r, or ok=false if its parent is unreachable
// or it adds too little non-test Go.
func resolve(ctx context.Context, x execx.Exec, o SelectOptions, r LedgerRow) (Landing, bool, error) {
	out, err := x.Run(ctx, "", nil, "git", "-C", o.Repo, "rev-parse", r.LandedCommit+"^1")
	if err != nil {
		return Landing{}, false, err
	}
	base := strings.TrimSpace(string(out.Stdout))
	if out.Exit != 0 || !sha40.MatchString(base) {
		return Landing{}, false, nil
	}
	files, err := ChangedGoFiles(ctx, x, o.Repo, base, r.LandedCommit)
	if err != nil {
		return Landing{}, false, err
	}
	added := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Path, "_test.go") {
			added += f.Added
		}
	}
	if added < o.MinGoAdded {
		return Landing{}, false, nil
	}
	return Landing{Row: r, Base: base, GoAdded: added}, true, nil
}
