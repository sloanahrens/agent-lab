package corpus

import (
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

// QuotaFilter returns the mutants a corpus build may still try. An operation
// whose kept count is already at least maxPerOp is dropped, so one operation
// cannot fill the corpus; of the rest, operators that edit non-test code are returned
// alone when any remain, since a kept mutant must pass the repo's tests and a
// deleted test assertion is the one operator that reliably does. Input order is
// preserved. maxPerOp 0 turns the cap off; a negative maxPerOp is an error. A
// nil kept counts as zero for every operation. Neither c nor kept is changed,
// and an empty result means nothing is allowed, not an error.
func QuotaFilter(c []mutate.Mutant, kept map[mutate.Op]int, maxPerOp int) ([]mutate.Mutant, error) {
	switch {
	case maxPerOp < 0:
		return nil, fmt.Errorf("corpus: quota: maxPerOp %d is negative", maxPerOp)
	case maxPerOp == 0:
		return c, nil
	}
	left := make([]mutate.Mutant, 0, len(c))
	var nonTest []mutate.Mutant
	for _, m := range c {
		if kept[m.Op] >= maxPerOp {
			continue
		}
		left = append(left, m)
		if m.Op != mutate.DropAssert {
			nonTest = append(nonTest, m)
		}
	}
	if len(nonTest) > 0 {
		return nonTest, nil
	}
	return left, nil
}

// SkipOps returns the mutants whose operation is not in skip, in input order.
// A nil or empty skip returns c unchanged, an unknown name removes nothing, and
// an empty result means nothing is allowed, not an error; neither input changes.
func SkipOps(c []mutate.Mutant, skip []mutate.Op) []mutate.Mutant {
	if len(skip) == 0 {
		return c
	}
	dropped := make(map[mutate.Op]struct{}, len(skip))
	for _, op := range skip {
		dropped[op] = struct{}{}
	}
	left := make([]mutate.Mutant, 0, len(c))
	for _, m := range c {
		if _, ok := dropped[m.Op]; ok {
			continue
		}
		left = append(left, m)
	}
	return left
}
