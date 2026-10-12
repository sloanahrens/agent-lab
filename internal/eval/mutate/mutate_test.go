package mutate

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func whole(src []byte) []Range {
	return []Range{{Start: 1, End: bytes.Count(src, []byte("\n")) + 2}}
}

// lineStart returns the byte offset of the first byte of 1-based line n.
func lineStart(src []byte, n int) int {
	off := 0
	for i := 1; i < n; i++ {
		off += bytes.IndexByte(src[off:], '\n') + 1
	}
	return off
}

type want struct {
	op        Op
	line      int
	orig, new string
}

func (w want) offset(t *testing.T, src []byte) int {
	t.Helper()
	start := lineStart(src, w.line)
	i := bytes.Index(src[start:], []byte(w.orig))
	if i < 0 {
		t.Fatalf("fixture line %d has no %q", w.line, w.orig)
	}
	return start + i
}

func checkInvariants(t *testing.T, src []byte, ms []Mutant) {
	t.Helper()
	for _, m := range ms {
		if m.Orig == "" {
			t.Errorf("%+v: empty Orig", m)
		}
		if got := string(src[m.Offset : m.Offset+len(m.Orig)]); got != m.Orig {
			t.Errorf("%s@%d: Orig %q not at Offset, found %q", m.Op, m.Line, m.Orig, got)
		}
		if line := bytes.Count(src[:m.Offset], []byte("\n")) + 1; line != m.Line {
			t.Errorf("%s: Line = %d, offset is on line %d", m.Op, m.Line, line)
		}
		applied, err := Apply(src, m.Offset, m.Orig, m.New)
		if err != nil {
			t.Errorf("%s@%d: Apply: %v", m.Op, m.Line, err)
			continue
		}
		if !bytes.Equal(applied, m.Src) {
			t.Errorf("%s@%d: Apply != Src", m.Op, m.Line)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), m.File, m.Src, 0); err != nil {
			t.Errorf("%s@%d: mutant does not parse: %v", m.Op, m.Line, err)
		}
		end := m.Offset + len(m.Orig)
		if !bytes.Equal(m.Src[:m.Offset], src[:m.Offset]) ||
			!bytes.HasSuffix(m.Src, src[end:]) ||
			len(m.Src) != len(src)-len(m.Orig)+len(m.New) {
			t.Errorf("%s@%d: diff is larger than the edit", m.Op, m.Line)
		}
	}
}

func TestCandidatesSample(t *testing.T) {
	src := readFixture(t, "sample.go.txt")
	wants := []want{
		{InvertCond, 11, "!=", "=="},
		{DropErrCheck, 12, "return nil, err", "_ = err"},
		{InvertCond, 14, ">", "<="},
		{InvertCond, 22, "<", ">="},
		{OffByOne, 22, "0", "1"},
		{InvertCond, 22, ">=", "<"},
		{OffByOne, 25, "0", "1"},
		{InvertCond, 29, "!=", "=="},
		{DropErrCheck, 30, "return closeErr", "_ = closeErr"},
	}
	got, err := Candidates("sample.go", src, whole(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(wants) {
		for _, m := range got {
			t.Logf("got %s line %d %q -> %q", m.Op, m.Line, m.Orig, m.New)
		}
		t.Fatalf("got %d candidates, want %d", len(got), len(wants))
	}
	for i, w := range wants {
		m := got[i]
		if m.Op != w.op || m.Line != w.line || m.Orig != w.orig || m.New != w.new ||
			m.Offset != w.offset(t, src) || m.File != "sample.go" {
			t.Errorf("candidate %d = %s %s line %d off %d %q -> %q; want %+v off %d",
				i, m.File, m.Op, m.Line, m.Offset, m.Orig, m.New, w, w.offset(t, src))
		}
	}
	checkInvariants(t, src, got)
}

func TestCandidatesTestFile(t *testing.T) {
	src := readFixture(t, "sample_test.go.txt")
	got, err := Candidates("sample_test.go", src, whole(src))
	if err != nil {
		t.Fatal(err)
	}
	wants := []want{
		{DropAssert, 7, "if len(got) != 2 {\n\t\tt.Fatalf(\"len = %d\", len(got))\n\t}", ""},
		{DropAssert, 10, "if string(got) != \"ab\" {\n\t\tt.Errorf(\"got %q\", got)\n\t}", ""},
	}
	if len(got) != len(wants) {
		t.Fatalf("got %d candidates, want %d: %+v", len(got), len(wants), got)
	}
	for i, w := range wants {
		m := got[i]
		if m.Op != w.op || m.Line != w.line || m.Orig != w.orig || m.New != w.new ||
			m.Offset != w.offset(t, src) {
			t.Errorf("candidate %d = %s line %d off %d %q -> %q; want %+v", i, m.Op, m.Line, m.Offset, m.Orig, m.New, w)
		}
	}
	checkInvariants(t, src, got)
}

func TestOperatorRouting(t *testing.T) {
	// Test sources get only drop-assert; the same text in a non-test file
	// gets everything but.
	src := readFixture(t, "sample_test.go.txt")
	ms, err := Candidates("sample.go", src, whole(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 {
		t.Fatal("expected non-test operators to fire on the test fixture text")
	}
	for _, m := range ms {
		if m.Op == DropAssert {
			t.Errorf("non-test file produced %s", m.Op)
		}
	}
	prod := readFixture(t, "sample.go.txt")
	ms, err = Candidates("sample_test.go", prod, whole(prod))
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 0 {
		t.Errorf("test file with no assertions produced %+v", ms)
	}
}

func TestAddedRanges(t *testing.T) {
	test := readFixture(t, "sample_test.go.txt")
	prod := readFixture(t, "sample.go.txt")
	tests := []struct {
		name  string
		file  string
		src   []byte
		added []Range
		want  []want
	}{
		{"no ranges", "sample.go", prod, nil, nil},
		{"single line", "sample.go", prod, []Range{{14, 14}}, []want{{InvertCond, 14, ">", "<="}}},
		{"return line only", "sample.go", prod, []Range{{12, 12}}, []want{{DropErrCheck, 12, "return nil, err", "_ = err"}}},
		{"range edges inclusive", "sample.go", prod, []Range{{25, 25}, {29, 30}}, []want{
			{OffByOne, 25, "0", "1"},
			{InvertCond, 29, "!=", "=="},
			{DropErrCheck, 30, "return closeErr", "_ = closeErr"},
		}},
		{"span inside range", "sample_test.go", test, []Range{{7, 9}}, []want{
			{DropAssert, 7, "if len(got) != 2 {\n\t\tt.Fatalf(\"len = %d\", len(got))\n\t}", ""},
		}},
		{"span straddles end", "sample_test.go", test, []Range{{7, 8}}, nil},
		{"span straddles start", "sample_test.go", test, []Range{{8, 9}}, nil},
		{"span split across two ranges", "sample_test.go", test, []Range{{7, 7}, {8, 9}}, nil},
		{"range after file", "sample_test.go", test, []Range{{100, 120}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Candidates(tt.file, tt.src, tt.added)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d candidates, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, w := range tt.want {
				m := got[i]
				if m.Op != w.op || m.Line != w.line || m.Orig != w.orig || m.New != w.new || m.Offset != w.offset(t, tt.src) {
					t.Errorf("candidate %d = %s line %d %q -> %q; want %+v", i, m.Op, m.Line, m.Orig, m.New, w)
				}
			}
			checkInvariants(t, tt.src, got)
		})
	}
}

type brief struct {
	Op        Op
	Orig, New string
}

func briefs(ms []Mutant, op Op) []brief {
	var out []brief
	for _, m := range ms {
		if m.Op == op {
			out = append(out, brief{m.Op, m.Orig, m.New})
		}
	}
	return out
}

func TestOperatorEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		file string
		src  string
		op   Op
		want []brief
	}{
		{"invert covers && and || operands", "a.go", `package a

func f(a, b, c int) bool {
	if a == 1 && b < 2 || c <= 3 {
		return true
	}
	return false
}
`, InvertCond, []brief{{InvertCond, "==", "!="}, {InvertCond, "<", ">="}, {InvertCond, "<=", ">"}}},
		{"invert ignores comparisons outside if conditions", "a.go", `package a

func f(a, b int) bool {
	ok := a == b
	for a < b {
		a++
	}
	return ok
}
`, InvertCond, nil},
		{"invert >= and != and >", "a.go", `package a

func f(a int) {
	if a >= 1 {
	} else if a != 2 {
	} else if a > 3 {
	}
}
`, InvertCond, []brief{{InvertCond, ">=", "<"}, {InvertCond, "!=", "=="}, {InvertCond, ">", "<="}}},
		{"drop-err-check name rules", "a.go", `package a

func f() error {
	if err != nil {
		return err
	}
	if readErr != nil {
		return readErr
	}
	if lasterr != nil {
		return lasterr
	}
	if e != nil {
		return e
	}
	if errno != nil {
		return errno
	}
	if err == nil {
		return err
	}
	return nil
}
`, DropErrCheck, []brief{
			{DropErrCheck, "return err", "_ = err"},
			{DropErrCheck, "return readErr", "_ = readErr"},
			{DropErrCheck, "return lasterr", "_ = lasterr"},
		}},
		{"drop-err-check needs a direct return", "a.go", `package a

func f() error {
	if err != nil {
		log(err)
	}
	if err != nil {
		for {
			return err
		}
	}
	if err != nil {
		log(err)
		return wrap(err)
	}
	return nil
}
`, DropErrCheck, []brief{{DropErrCheck, "return wrap(err)", "_ = err"}}},
		{"drop-err-check with init statement", "a.go", `package a

func f() error {
	if err := g(); err != nil {
		return err
	}
	return nil
}
`, DropErrCheck, []brief{{DropErrCheck, "return err", "_ = err"}}},
		{"off-by-one operand and bounds only", "a.go", `package a

func f(x []int, n int) {
	y := 5
	g(7)
	_ = n == 10
	_ = x[3]
	_ = x[1:n]
	_ = x[:4]
	_ = x[n:n:9]
	_ = 0 < n
}
`, OffByOne, []brief{
			{OffByOne, "10", "11"},
			{OffByOne, "3", "4"},
			{OffByOne, "1", "2"},
			{OffByOne, "4", "5"},
			{OffByOne, "9", "10"},
			{OffByOne, "0", "1"},
		}},
		{"off-by-one skips non-decimal and huge literals", "a.go", `package a

func f(n int) {
	_ = n == 0x10
	_ = n == 1_000
	_ = n == 010
	_ = n == 1073741824
	_ = n == 1073741823
	_ = n == 2.5
	_ = n == 'a'
}
`, OffByOne, []brief{{OffByOne, "1073741823", "1073741824"}}},
		{"drop-assert matches Error Errorf Fatal Fatalf only", "a_test.go", `package a

import "testing"

func TestX(t *testing.T) {
	if a {
		t.Error("x")
	}
	if a {
		t.Errorf("x")
	}
	if a {
		t.Fatal("x")
	}
	if a {
		t.Fatalf("x")
	}
	if a {
		t.Log("x")
	}
	if a {
		t.Skip("x")
	}
}
`, DropAssert, []brief{
			{DropAssert, "if a {\n\t\tt.Error(\"x\")\n\t}", ""},
			{DropAssert, "if a {\n\t\tt.Errorf(\"x\")\n\t}", ""},
			{DropAssert, "if a {\n\t\tt.Fatal(\"x\")\n\t}", ""},
			{DropAssert, "if a {\n\t\tt.Fatalf(\"x\")\n\t}", ""},
		}},
		{"drop-assert nested call in body", "a_test.go", `package a

import "testing"

func TestX(t *testing.T) {
	for _, c := range cases {
		if c.bad {
			func() { t.Error("x") }()
		}
	}
}
`, DropAssert, []brief{{DropAssert, "if c.bad {\n\t\t\tfunc() { t.Error(\"x\") }()\n\t\t}", ""}}},
		{"drop-assert on else-if would not parse and is dropped", "a_test.go", `package a

import "testing"

func TestX(t *testing.T) {
	if a {
	} else if b {
		t.Error("x")
	}
}
`, DropAssert, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte(tt.src)
			got, err := Candidates(tt.file, src, whole(src))
			if err != nil {
				t.Fatal(err)
			}
			if b := briefs(got, tt.op); !reflect.DeepEqual(b, tt.want) {
				t.Errorf("got %+v\nwant %+v", b, tt.want)
			}
			checkInvariants(t, src, got)
		})
	}
}

func TestCandidatesSorted(t *testing.T) {
	src := readFixture(t, "sample.go.txt")
	got, err := Candidates("sample.go", src, whole(src))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(got); i++ {
		a, b := got[i-1], got[i]
		if a.Offset > b.Offset || (a.Offset == b.Offset && a.Op > b.Op) {
			t.Errorf("candidates %d,%d out of order: %d/%s then %d/%s", i-1, i, a.Offset, a.Op, b.Offset, b.Op)
		}
	}
}

func TestCandidatesParseError(t *testing.T) {
	for _, file := range []string{"x.go", "x_test.go"} {
		src := []byte("package x\n\nfunc {\n")
		if _, err := Candidates(file, src, []Range{{1, 10}}); err == nil {
			t.Errorf("%s: expected parse error", file)
		}
	}
}

func TestChoose(t *testing.T) {
	if _, ok := Choose(nil, 1); ok {
		t.Error("Choose(nil) ok = true")
	}
	if _, ok := Choose([]Mutant{}, 1); ok {
		t.Error("Choose(empty) ok = true")
	}
	src := readFixture(t, "sample.go.txt")
	c, err := Candidates("sample.go", src, whole(src))
	if err != nil {
		t.Fatal(err)
	}
	// Same input and seed give the same mutant, regardless of input order.
	rev := make([]Mutant, len(c))
	for i := range c {
		rev[len(c)-1-i] = c[i]
	}
	seen := map[int]bool{}
	for seed := int64(0); seed < 64; seed++ {
		a, ok := Choose(c, seed)
		if !ok {
			t.Fatal("Choose ok = false")
		}
		b, _ := Choose(c, seed)
		r, _ := Choose(rev, seed)
		if a.Offset != b.Offset || a.Op != b.Op || a.Offset != r.Offset || a.Op != r.Op {
			t.Fatalf("seed %d: not deterministic: %v %v %v", seed, a.Offset, b.Offset, r.Offset)
		}
		seen[a.Offset] = true
	}
	if len(seen) < 2 {
		t.Error("64 seeds all chose the same mutant")
	}
	one, ok := Choose(c[:1], 99)
	if !ok || one.Offset != c[0].Offset {
		t.Error("single candidate not chosen")
	}
	// Choose must not reorder the caller's slice.
	before := c[0].Offset
	Choose(rev, 3)
	if c[0].Offset != before {
		t.Error("input mutated")
	}
}

func TestApply(t *testing.T) {
	src := []byte("hello world")
	got, err := Apply(src, 6, "world", "there!")
	if err != nil || string(got) != "hello there!" {
		t.Fatalf("Apply = %q, %v", got, err)
	}
	if string(src) != "hello world" {
		t.Error("Apply modified its input")
	}
	got[0] = 'J'
	if string(src) != "hello world" {
		t.Error("result aliases input")
	}
	got, err = Apply(src, 5, " world", "")
	if err != nil || string(got) != "hello" {
		t.Fatalf("delete: %q, %v", got, err)
	}
	for _, tt := range []struct {
		name   string
		offset int
		orig   string
	}{
		{"mismatch", 6, "wurld"},
		{"wrong offset", 5, "world"},
		{"negative offset", -1, "hello"},
		{"offset past end", 99, "x"},
		{"span past end", 8, "rld!!"},
		{"empty orig", 3, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Apply(src, tt.offset, tt.orig, "X"); err == nil {
				t.Error("expected error")
			} else if !strings.Contains(err.Error(), "mutate") {
				t.Errorf("error %q lacks package prefix", err)
			}
		})
	}
}
