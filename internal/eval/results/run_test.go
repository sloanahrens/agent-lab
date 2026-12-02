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
