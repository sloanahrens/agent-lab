package results

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func ok(id, arm string) Result {
	return Result{CaseID: id, Arm: arm, Status: StatusOK, WallMS: 10,
		Verdict: Verdict{Score: 0.8, Verdict: VerdictApprove, Findings: []Finding{{ID: "f1", Severity: "low", Path: "a.go", Line: 3, Title: "t"}}}}
}

func TestValidate(t *testing.T) {
	bad := []Result{
		{CaseID: "../x", Arm: "a", Status: StatusError, Err: "e"},
		{CaseID: "x", Arm: "a/b", Status: StatusError, Err: "e"},
		{CaseID: "x", Arm: "a", Status: "weird"},
		{CaseID: "x", Arm: "a", Status: StatusError},
		{CaseID: "x", Arm: "a", Status: StatusOK, Verdict: Verdict{Score: 0.5, Verdict: "maybe"}},
		{CaseID: "x", Arm: "a", Status: StatusOK, Verdict: Verdict{Score: 1.5, Verdict: VerdictApprove}},
		{CaseID: "x", Arm: "a", Status: StatusOK, Verdict: Verdict{Score: 0.5, Verdict: VerdictApprove, Findings: []Finding{{Path: ""}}}},
	}
	for i, r := range bad {
		if r.Validate() == nil {
			t.Errorf("bad[%d] validated", i)
		}
	}
	if err := ok("x", "a").Validate(); err != nil {
		t.Fatal(err)
	}
	e := Result{CaseID: "x", Arm: "a", Status: StatusError, Err: "timeout"}
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestWriteReadRoundTripAndResume(t *testing.T) {
	dir, err := Dir(t.TempDir(), "2026-10-11", "flash")
	if err != nil {
		t.Fatal(err)
	}
	r := ok("al-1-seeded", "flash")
	if Exists(dir, r.CaseID) {
		t.Fatal("nothing written yet")
	}
	if err := Write(dir, r, false); err != nil {
		t.Fatal(err)
	}
	if !Exists(dir, r.CaseID) {
		t.Fatal("result should exist")
	}
	if err := Write(dir, r, false); err != nil {
		t.Fatalf("identical rewrite must be a no-op: %v", err)
	}
	r2 := r
	r2.WallMS = 99
	if err := Write(dir, r2, false); !errors.Is(err, ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	if err := Write(dir, r2, true); err != nil {
		t.Fatalf("force must overwrite: %v", err)
	}
	got, err := Read(dir)
	if err != nil || len(got) != 1 || got[0].WallMS != 99 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestReadRejectsCorruptAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"case_id":"a","arm":"x","status":"error","err":"e","bogus":1}`), 0o644)
	if _, err := Read(dir); err == nil {
		t.Fatal("unknown field must fail")
	}
	os.WriteFile(filepath.Join(dir, "a.json"), []byte(`not json`), 0o644)
	if _, err := Read(dir); err == nil {
		t.Fatal("corrupt file must fail")
	}
}

func TestReadDateCollectsAllArms(t *testing.T) {
	root := t.TempDir()
	for _, arm := range []string{"flash", "sonnet"} {
		d, _ := Dir(root, "2026-10-11", arm)
		if err := Write(d, ok("c1", arm), false); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := ReadDate(root, "2026-10-11")
	if err != nil || len(rs) != 2 {
		t.Fatalf("got %d %v", len(rs), err)
	}
	if _, err := ReadDate(root, "../x"); err == nil {
		t.Fatal("unsafe date must fail")
	}
}

func TestGet(t *testing.T) {
	dir := t.TempDir()
	if _, found, err := Get(dir, "c1"); err != nil || found {
		t.Fatalf("missing: found=%v err=%v", found, err)
	}
	if _, found, err := Get(dir, "../c1"); err == nil || found {
		t.Fatalf("unsafe id: found=%v err=%v", found, err)
	}
	want := ok("c1", "a")
	if err := Write(dir, want, false); err != nil {
		t.Fatal(err)
	}
	got, found, err := Get(dir, "c1")
	if err != nil || !found || got.CaseID != "c1" || got.Verdict.Score != want.Verdict.Score {
		t.Fatalf("got %+v found=%v err=%v", got, found, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, found, err := Get(dir, "bad"); err == nil || found {
		t.Fatalf("invalid file: found=%v err=%v", found, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wrong.json"), []byte(`{"case_id":"other","arm":"a","status":"error","err":"e","verdict":{"score":0,"verdict":"","findings":null},"wall_ms":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Get(dir, "wrong"); err == nil {
		t.Fatal("file holding a different case id should be an error")
	}
}

func TestIsTimeout(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		r    Result
		want bool
	}{
		{"stored om deadline", Result{Status: StatusError, Err: "om exit 2:  deadline exceeded; stderr: connectors are disabled"}, true},
		{"harness timeout", Result{Status: StatusError, Err: "om timed out: stderr tail"}, true},
		{"other om exit", Result{Status: StatusError, Err: "om exit 2: some other failure"}, false},
		{"did not run", Result{Status: StatusError, Err: "om did not run: boom"}, false},
		{"ok with deadline text", Result{Status: StatusOK, Err: "deadline exceeded"}, false},
		{"error with deadline err", Result{Status: StatusError, Err: "deadline exceeded"}, true},
	} {
		if IsTimeout(c.r) != c.want {
			t.Errorf("%s: IsTimeout(%+v) != %v", c.name, c.r, c.want)
		}
	}
}
