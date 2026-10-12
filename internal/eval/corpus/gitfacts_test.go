package corpus

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

func fakeOut(s string) *execx.Fake {
	return &execx.Fake{Handler: func(c execx.Call) (execx.Output, error) {
		return execx.Output{Stdout: []byte(s)}, nil
	}}
}

func TestChangedGoFiles(t *testing.T) {
	f := fakeOut("10\t2\ta.go\n5\t0\ta_test.go\n-\t-\timg.go\n7\t1\tREADME.md\n3\t3\tpkg/b.go\n")
	got, err := ChangedGoFiles(context.Background(), f, "/r", "base", "landed")
	if err != nil {
		t.Fatal(err)
	}
	want := []FileStat{{"a.go", 10}, {"a_test.go", 5}, {"pkg/b.go", 3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if line := f.Calls()[0].Line(); line != "git -C /r diff --numstat base landed" {
		t.Fatalf("cmd: %s", line)
	}
}

func TestChangedGoFilesGitFailure(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{Exit: 128, Stderr: []byte("bad")}, nil
	}}
	if _, err := ChangedGoFiles(context.Background(), f, "/r", "b", "l"); err == nil {
		t.Fatal("want error")
	}
}

func TestAddedRanges(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/a.go b/a.go",
		"--- a/a.go",
		"+++ b/a.go",
		"@@ -3 +3 @@ func x() {",
		"@@ -10,2 +11,4 @@",
		"@@ -20,3 +25,0 @@",
		"@@ -30,0 +40,2 @@",
		"@@ -50,1 +60 @@",
		"",
	}, "\n")
	f := fakeOut(diff)
	got, err := AddedRanges(context.Background(), f, "/r", "base", "landed", "a.go")
	if err != nil {
		t.Fatal(err)
	}
	want := []mutate.Range{{Start: 3, End: 3}, {Start: 11, End: 14}, {Start: 40, End: 41}, {Start: 60, End: 60}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if line := f.Calls()[0].Line(); line != "git -C /r diff -U0 base landed -- a.go" {
		t.Fatalf("cmd: %s", line)
	}
}

func TestAddedRangesPureDeletion(t *testing.T) {
	got, err := AddedRanges(context.Background(), fakeOut("@@ -4,2 +3,0 @@\n"), "/r", "b", "l", "a.go")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %+v %v", got, err)
	}
}
