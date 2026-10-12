// Package mutate seeds single, deterministic defects into Go source for the
// om-review eval. Every edit is a byte-level replacement of an exact source
// span, never a reprint of the AST, so the resulting diff is only the mutation.
package mutate

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand"
	"sort"
	"strconv"
	"strings"
)

// Op names a mutation operator.
type Op string

const (
	// InvertCond replaces a comparison operator inside an if condition with
	// its inverse.
	InvertCond Op = "invert-cond"
	// DropErrCheck replaces the return in an `if err != nil` body with `_ = err`.
	DropErrCheck Op = "drop-err-check"
	// OffByOne increments an integer literal used in a comparison or as an
	// index or slice bound.
	OffByOne Op = "off-by-one"
	// DropAssert deletes an if statement in a test that reports failure.
	DropAssert Op = "drop-assert"
)

// Range is a 1-based inclusive line range of lines a landing added.
type Range struct{ Start, End int }

// Mutant is one candidate edit. Offset is the byte offset of Orig in the
// original source, Line the 1-based line where the edit starts, and Src the
// full mutated file.
type Mutant struct {
	Op     Op
	File   string
	Line   int
	Offset int
	Orig   string
	New    string
	Src    []byte
}

var inverse = map[token.Token]string{
	token.EQL: "!=",
	token.NEQ: "==",
	token.LSS: ">=",
	token.LEQ: ">",
	token.GTR: "<=",
	token.GEQ: "<",
}

// edit is a pending replacement of src[start:end].
type edit struct {
	op         Op
	start, end int
	repl       string
}

// Candidates returns every mutant of src whose whole edited span lies inside
// one of the added ranges and whose mutated source still parses, ordered by
// Offset then Op. Files named *_test.go get only DropAssert; all others get
// the remaining operators. A src that does not parse is an error.
func Candidates(file string, src []byte, added []Range) ([]Mutant, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		return nil, fmt.Errorf("mutate: parse %s: %w", file, err)
	}
	off := func(p token.Pos) int { return fset.Position(p).Offset }

	var edits []edit
	if strings.HasSuffix(file, "_test.go") {
		edits = dropAsserts(f, off)
	} else {
		edits = append(edits, invertConds(f, off)...)
		edits = append(edits, dropErrChecks(f, off)...)
		edits = append(edits, offByOnes(f, off)...)
	}

	var out []Mutant
	for _, e := range edits {
		if e.start < 0 || e.end <= e.start || e.end > len(src) {
			continue
		}
		startLine, endLine := lineOf(src, e.start), lineOf(src, e.end-1)
		if !within(added, startLine, endLine) {
			continue
		}
		orig := string(src[e.start:e.end])
		mut, err := Apply(src, e.start, orig, e.repl)
		if err != nil {
			continue
		}
		if _, err := parser.ParseFile(token.NewFileSet(), file, mut, 0); err != nil {
			continue
		}
		out = append(out, Mutant{
			Op: e.op, File: file, Line: startLine, Offset: e.start,
			Orig: orig, New: e.repl, Src: mut,
		})
	}
	sortMutants(out)
	return out, nil
}

// Choose picks one candidate deterministically: the same candidates and seed
// always give the same mutant. ok is false when c is empty.
func Choose(c []Mutant, seed int64) (Mutant, bool) {
	if len(c) == 0 {
		return Mutant{}, false
	}
	s := append([]Mutant(nil), c...)
	sortMutants(s)
	return s[rand.New(rand.NewSource(seed)).Intn(len(s))], true
}

func sortMutants(m []Mutant) {
	sort.SliceStable(m, func(i, j int) bool {
		if m[i].Offset != m[j].Offset {
			return m[i].Offset < m[j].Offset
		}
		return m[i].Op < m[j].Op
	})
}

func within(added []Range, start, end int) bool {
	for _, r := range added {
		if start >= r.Start && end <= r.End {
			return true
		}
	}
	return false
}

func invertConds(f *ast.File, off func(token.Pos) int) []edit {
	var out []edit
	seen := map[int]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		ast.Inspect(ifs.Cond, func(n ast.Node) bool {
			b, ok := n.(*ast.BinaryExpr)
			if !ok {
				return true
			}
			inv, ok := inverse[b.Op]
			if !ok {
				return true
			}
			start := off(b.OpPos)
			if !seen[start] {
				seen[start] = true
				out = append(out, edit{InvertCond, start, start + len(b.Op.String()), inv})
			}
			return true
		})
		return true
	})
	return out
}

func dropErrChecks(f *ast.File, off func(token.Pos) int) []edit {
	var out []edit
	ast.Inspect(f, func(n ast.Node) bool {
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		b, ok := ifs.Cond.(*ast.BinaryExpr)
		if !ok || b.Op != token.NEQ {
			return true
		}
		id, ok := b.X.(*ast.Ident)
		nilID, ok2 := b.Y.(*ast.Ident)
		if !ok || !ok2 || nilID.Name != "nil" || !errName(id.Name) {
			return true
		}
		for _, st := range ifs.Body.List {
			if r, ok := st.(*ast.ReturnStmt); ok {
				out = append(out, edit{DropErrCheck, off(r.Pos()), off(r.End()), "_ = " + id.Name})
			}
		}
		return true
	})
	return out
}

func errName(s string) bool {
	return s == "err" || strings.HasSuffix(s, "Err") || strings.HasSuffix(s, "err")
}

func offByOnes(f *ast.File, off func(token.Pos) int) []edit {
	var out []edit
	seen := map[int]bool{}
	lit := func(e ast.Expr) {
		bl, ok := e.(*ast.BasicLit)
		if !ok || bl.Kind != token.INT {
			return
		}
		if len(bl.Value) > 1 && bl.Value[0] == '0' || strings.ContainsAny(bl.Value, "_xXbBoO") {
			return
		}
		v, err := strconv.ParseUint(bl.Value, 10, 64)
		if err != nil || v >= 1<<30 {
			return
		}
		start := off(bl.Pos())
		if !seen[start] {
			seen[start] = true
			out = append(out, edit{OffByOne, start, start + len(bl.Value), strconv.FormatUint(v+1, 10)})
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if _, ok := inverse[n.Op]; ok {
				lit(n.X)
				lit(n.Y)
			}
		case *ast.IndexExpr:
			lit(n.Index)
		case *ast.SliceExpr:
			lit(n.Low)
			lit(n.High)
			lit(n.Max)
		}
		return true
	})
	return out
}

var assertCalls = map[string]bool{"Error": true, "Errorf": true, "Fatal": true, "Fatalf": true}

func dropAsserts(f *ast.File, off func(token.Pos) int) []edit {
	var out []edit
	ast.Inspect(f, func(n ast.Node) bool {
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		found := false
		ast.Inspect(ifs.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && assertCalls[sel.Sel.Name] {
					found = true
				}
			}
			return !found
		})
		if found {
			out = append(out, edit{DropAssert, off(ifs.Pos()), off(ifs.End()), ""})
		}
		return true
	})
	return out
}
