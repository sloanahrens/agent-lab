package results

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const validRunJSON = `{"date":"2026-10-11","arms":[{"name":"baseline","model":"m20","backend":["om","claude"],"harness_commit":"abc123","om_version":"1.2.3","started":"2026-10-11T09:00:00Z"},{"name":"flash","model":"flash","backend":["om"],"harness_commit":"def456","om_version":"1.2.3","started":"2026-10-11T10:00:00Z"}]}`

var wantArms = []RunArm{
	{Name: "baseline", Model: "m20", Backend: []string{"om", "claude"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T09:00:00Z"},
	{Name: "flash", Model: "flash", Backend: []string{"om"}, HarnessCommit: "def456", OmVersion: "1.2.3", Started: "2026-10-11T10:00:00Z"},
}

func writeRun(t *testing.T, root, date, body string) {
	t.Helper()
	dir := filepath.Join(root, date)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, RunFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMultiArmRunReadValid(t *testing.T) {
	root := t.TempDir()
	writeRun(t, root, "2026-10-11", validRunJSON)
	got, found, err := ReadRun(root, "2026-10-11")
	if err != nil || !found || got.Date != "2026-10-11" || !reflect.DeepEqual(got.Arms, wantArms) {
		t.Fatalf("found=%v record=%+v err=%v", found, got, err)
	}
}

func TestMultiArmRunReadMissing(t *testing.T) {
	if got, found, err := ReadRun(t.TempDir(), "2026-10-11"); err != nil || found || got.Date != "" || len(got.Arms) != 0 {
		t.Fatalf("found=%v record=%+v err=%v", found, got, err)
	}
}

func TestMultiArmRunReadValidate(t *testing.T) {
	good := wantArms[1]
	muts := []func(*RunArm){
		func(a *RunArm) { a.Name = "../x" },
		func(a *RunArm) { a.Model = "" },
		func(a *RunArm) { a.Backend = nil },
		func(a *RunArm) { a.Backend = []string{""} },
		func(a *RunArm) { a.HarnessCommit = "" },
		func(a *RunArm) { a.OmVersion = "" },
		func(a *RunArm) { a.Started = "yesterday" },
	}
	for i, m := range muts {
		a := good
		m(&a)
		if a.Validate() == nil {
			t.Errorf("arm[%d] validated", i)
		}
	}
	for i, r := range []RunRecord{
		{Date: "../x", Arms: []RunArm{good}},
		{Date: "d"},
		{Date: "d", Arms: []RunArm{good, good}},
		{Date: "d", Arms: []RunArm{{Name: "x"}}},
	} {
		if r.Validate() == nil {
			t.Errorf("record[%d] validated", i)
		}
	}
}

func TestMultiArmRunWriteRoundTrip(t *testing.T) {
	root := t.TempDir()
	const date = "2026-10-11"
	// Given in reverse name order: WriteRun must store the arms sorted by name.
	if err := WriteRun(root, date, []RunArm{wantArms[1], wantArms[0]}); err != nil {
		t.Fatalf("WriteRun: %v", err)
	}
	got, found, err := ReadRun(root, date)
	if err != nil || !found || got.Date != date || !reflect.DeepEqual(got.Arms, wantArms) {
		t.Fatalf("found=%v record=%+v err=%v", found, got, err)
	}
	if info, err := os.Stat(filepath.Join(root, date, RunFile)); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("stat=%v err=%v", info, err)
	}
}

func TestMultiArmRunWriteUpsert(t *testing.T) {
	root := t.TempDir()
	const date = "2026-10-11"
	if err := WriteRun(root, date, wantArms); err != nil {
		t.Fatalf("first WriteRun: %v", err)
	}
	changed := wantArms[1]
	changed.Model = "flash-2"
	changed.Started = "2026-10-11T11:00:00Z"
	if err := WriteRun(root, date, []RunArm{changed}); err != nil {
		t.Fatalf("second WriteRun: %v", err)
	}
	got, found, err := ReadRun(root, date)
	want := []RunArm{wantArms[0], changed}
	if err != nil || !found || !reflect.DeepEqual(got.Arms, want) {
		t.Fatalf("found=%v arms=%+v want=%+v err=%v", found, got.Arms, want, err)
	}
}

func TestMultiArmRunWriteRefusals(t *testing.T) {
	cases := []struct {
		name string
		date string
		arms []RunArm
		body string
	}{
		{"unsafe-date", "../x", []RunArm{wantArms[0]}, ""},
		{"no-arms", "2026-10-11", nil, validRunJSON},
		{"duplicate", "2026-10-11", []RunArm{wantArms[0], wantArms[0]}, validRunJSON},
		{"invalid-arm", "2026-10-11", []RunArm{{Name: "x"}}, validRunJSON},
		{"corrupt-existing", "2026-10-11", []RunArm{wantArms[0]}, "not json"},
	}
	for _, c := range cases {
		root := t.TempDir()
		if c.body != "" {
			writeRun(t, root, c.date, c.body)
		}
		if err := WriteRun(root, c.date, c.arms); err == nil {
			t.Errorf("%s: WriteRun accepted", c.name)
		} else if c.body != "" {
			if after, err := os.ReadFile(filepath.Join(root, c.date, RunFile)); err != nil {
				t.Errorf("%s: read back: %v", c.name, err)
			} else if string(after) != c.body {
				t.Errorf("%s: run.json changed to %q", c.name, after)
			}
		}
	}
}

func TestMultiArmRunReadRefusals(t *testing.T) {
	const date = "2026-10-11"
	bad := []struct {
		name, date, body string
		dir              bool
	}{
		{"corrupt", date, `not json`, false},
		{"trailing-value", date, validRunJSON + ` {}`, false},
		{"trailing-brace", date, validRunJSON + ` }`, false},
		{"trailing-bracket", date, validRunJSON + ` ]`, false},
		{"unknown", date, strings.Replace(validRunJSON, `"started":"2026-10-11T10:00:00Z"}`, `"started":"2026-10-11T10:00:00Z","bogus":1}`, 1), false},
		{"mismatch", date, strings.Replace(validRunJSON, `"date":"2026-10-11"`, `"date":"2026-10-10"`, 1), false},
		{"invalid", date, strings.Replace(validRunJSON, `"model":"flash"`, `"model":""`, 1), false},
		{"unreadable", date, "", true},
		{"unsafe", "../x", "", false},
	}
	for _, c := range bad {
		root := t.TempDir()
		path := filepath.Join(root, c.date, RunFile)
		switch {
		case c.dir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
		case c.body != "":
			writeRun(t, root, c.date, c.body)
		}
		rec, found, err := ReadRun(root, c.date)
		if err == nil || found || rec.Date != "" || len(rec.Arms) != 0 || !strings.Contains(err.Error(), path) {
			t.Fatalf("%s: found=%v record=%+v err=%v", c.name, found, rec, err)
		}
	}
}
