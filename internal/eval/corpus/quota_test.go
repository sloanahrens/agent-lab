package corpus

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

func mutant(op mutate.Op, file string, off int) mutate.Mutant {
	return mutate.Mutant{Op: op, File: file, Line: off, Offset: off, Orig: "orig", New: "new"}
}

func TestQuotaFilter(t *testing.T) {
	t.Parallel()
	off := mutate.OffByOne
	inv := mutate.InvertCond
	drop := mutate.DropAssert
	a := mutant(off, "a.go", 1)
	b := mutant(off, "a.go", 2)
	c := mutant(inv, "a.go", 3)
	d := mutant(drop, "a_test.go", 4)
	e := mutant(drop, "a_test.go", 5)
	rows := []struct {
		name    string
		in      []mutate.Mutant
		kept    map[mutate.Op]int
		max     int
		want    []mutate.Mutant
		wantErr string
	}{
		{
			name: "zero max returns input unchanged",
			in:   []mutate.Mutant{a, d, c},
			kept: map[mutate.Op]int{off: 9, drop: 9},
			max:  0,
			want: []mutate.Mutant{a, d, c},
		},
		{
			name:    "negative max errors naming the value",
			in:      []mutate.Mutant{a},
			max:     -3,
			wantErr: "-3",
		},
		{
			name: "operation at its cap is removed",
			in:   []mutate.Mutant{a, c},
			kept: map[mutate.Op]int{off: 2},
			max:  2,
			want: []mutate.Mutant{c},
		},
		{
			name: "operation under its cap stays",
			in:   []mutate.Mutant{a},
			kept: map[mutate.Op]int{off: 1},
			max:  2,
			want: []mutate.Mutant{a},
		},
		{
			name: "prefers non-test operators over drop-assert",
			in:   []mutate.Mutant{a, d, b, e},
			kept: nil, // a nil map counts as zero for every operation
			max:  5,
			want: []mutate.Mutant{a, b},
		},
		{
			name: "drop-assert only returned when no non-test remains",
			in:   []mutate.Mutant{d, e},
			kept: nil,
			max:  5,
			want: []mutate.Mutant{d, e},
		},
		{
			name: "capped sibling leaves only the other non-test operator",
			in:   []mutate.Mutant{a, d, c},
			kept: map[mutate.Op]int{off: 2},
			max:  2,
			want: []mutate.Mutant{c},
		},
		{
			name: "every operation at its cap yields empty with no error",
			in:   []mutate.Mutant{a, d},
			kept: map[mutate.Op]int{off: 2, drop: 2},
			max:  2,
			want: []mutate.Mutant{},
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			startIn := append([]mutate.Mutant(nil), r.in...)
			var startKept map[mutate.Op]int
			if r.kept != nil {
				startKept = make(map[mutate.Op]int, len(r.kept))
				for k, v := range r.kept {
					startKept[k] = v
				}
			}
			got, err := QuotaFilter(r.in, r.kept, r.max)
			if r.wantErr != "" {
				if err == nil {
					t.Fatalf("want error naming %q, got nil and %v", r.wantErr, got)
				}
				if !strings.Contains(err.Error(), r.wantErr) {
					t.Fatalf("error %q does not name %q", err, r.wantErr)
				}
				if got != nil {
					t.Fatalf("want no slice with the error, got %v", got)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if !reflect.DeepEqual(got, r.want) {
					t.Fatalf("got %v, want %v", got, r.want)
				}
			}
			if !reflect.DeepEqual(r.in, startIn) {
				t.Fatalf("input slice changed: %v -> %v", startIn, r.in)
			}
			if !reflect.DeepEqual(r.kept, startKept) {
				t.Fatalf("kept map changed: %v -> %v", startKept, r.kept)
			}
		})
	}
}

func TestSkipOpsRemovesTheListed(t *testing.T) {
	t.Parallel()
	off := mutant(mutate.OffByOne, "a.go", 1)
	inv := mutant(mutate.InvertCond, "a.go", 2)
	drop := mutant(mutate.DropAssert, "a_test.go", 3)
	errCheck := mutant(mutate.DropErrCheck, "b.go", 4)
	rows := []struct {
		name string
		in   []mutate.Mutant
		skip []mutate.Op
		want []mutate.Mutant
	}{
		{"one op removed", []mutate.Mutant{off, inv, drop}, []mutate.Op{mutate.InvertCond}, []mutate.Mutant{off, drop}},
		{"two ops removed", []mutate.Mutant{off, inv, drop, errCheck}, []mutate.Op{mutate.DropAssert, mutate.DropErrCheck}, []mutate.Mutant{off, inv}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			if got := SkipOps(r.in, r.skip); !reflect.DeepEqual(got, r.want) {
				t.Fatalf("SkipOps(%v, %v) = %v, want %v", r.in, r.skip, got, r.want)
			}
		})
	}
}

func TestSkipOpsEdges(t *testing.T) {
	t.Parallel()
	a := mutant(mutate.OffByOne, "a.go", 1)
	b := mutant(mutate.InvertCond, "a.go", 2)
	rows := []struct {
		name string
		in   []mutate.Mutant
		skip []mutate.Op
		want []mutate.Mutant
	}{
		{"nil skip unchanged", []mutate.Mutant{a, b}, nil, []mutate.Mutant{a, b}},
		{"empty skip unchanged", []mutate.Mutant{a, b}, []mutate.Op{}, []mutate.Mutant{a, b}},
		{"unknown name removes nothing", []mutate.Mutant{a, b}, []mutate.Op{mutate.Op("not-an-op")}, []mutate.Mutant{a, b}},
		{"skip every present op yields empty", []mutate.Mutant{a, b}, []mutate.Op{mutate.OffByOne, mutate.InvertCond}, []mutate.Mutant{}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			got := SkipOps(r.in, r.skip)
			if !reflect.DeepEqual(got, r.want) {
				t.Fatalf("SkipOps(%v, %v) = %v, want %v", r.in, r.skip, got, r.want)
			}
		})
	}
}

func TestSkipOpsDoesNotMutateItsInputs(t *testing.T) {
	t.Parallel()
	in := []mutate.Mutant{mutant(mutate.OffByOne, "a.go", 1), mutant(mutate.InvertCond, "a.go", 2), mutant(mutate.DropAssert, "a_test.go", 3)}
	skip := []mutate.Op{mutate.InvertCond}
	startIn := append([]mutate.Mutant(nil), in...)
	startSkip := append([]mutate.Op(nil), skip...)
	got := SkipOps(in, skip)
	if !reflect.DeepEqual(in, startIn) {
		t.Fatalf("input slice changed: %v -> %v", startIn, in)
	}
	if !reflect.DeepEqual(skip, startSkip) {
		t.Fatalf("skip slice changed: %v -> %v", startSkip, skip)
	}
	if len(got) != 2 {
		t.Fatalf("got %d mutants, want 2", len(got))
	}
}
