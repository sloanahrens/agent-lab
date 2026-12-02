package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

func TestMultiArmRunArmsBuilds(t *testing.T) {
	cfg := evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet", Model: "sonnet"}, {Name: "flash", Model: "deepseek-flash"}}}
	start := time.Date(2026, 10, 11, 12, 30, 0, 0, time.FixedZone("UTC+1", 3600))
	arms := []omrun.Arm{{Name: "flash", Backend: []string{"/opt/eval/bin/flash", "-p"}}, {Name: "sonnet", Backend: []string{"/opt/eval/bin/claude", "-p"}}}
	got, err := runArms(cfg, arms, "abc123", "1.2.3", start)
	if err != nil {
		t.Fatal(err)
	}
	want := []results.RunArm{
		{Name: "flash", Model: "deepseek-flash", Backend: []string{"/opt/eval/bin/flash", "-p"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
		{Name: "sonnet", Model: "sonnet", Backend: []string{"/opt/eval/bin/claude", "-p"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMultiArmRecordRunWrites(t *testing.T) {
	root := t.TempDir()
	cfg := evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet", Model: "sonnet"}, {Name: "flash", Model: "deepseek-flash"}}}
	start := time.Date(2026, 10, 11, 12, 30, 0, 0, time.FixedZone("UTC+1", 3600))
	arms := []omrun.Arm{{Name: "flash", Backend: []string{"/opt/eval/bin/flash"}}, {Name: "sonnet", Backend: []string{"/opt/eval/bin/claude"}}}
	if err := recordRun(root, "2026-10-11", cfg, arms, "abc123", "1.2.3", start); err != nil {
		t.Fatal(err)
	}
	rec, found, err := results.ReadRun(root, "2026-10-11")
	if err != nil || !found {
		t.Fatalf("ReadRun = %+v, %v, %v; want a written record", rec, found, err)
	}
	want := []results.RunArm{
		{Name: "flash", Model: "deepseek-flash", Backend: []string{"/opt/eval/bin/flash"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
		{Name: "sonnet", Model: "sonnet", Backend: []string{"/opt/eval/bin/claude"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
	}
	if !reflect.DeepEqual(rec.Arms, want) {
		t.Fatalf("arms = %+v, want %+v", rec.Arms, want)
	}
}

func TestMultiArmRecordRunRefusals(t *testing.T) {
	arms := []omrun.Arm{{Name: "sonnet", Backend: []string{"/opt/eval/bin/claude"}}}
	cases := []struct {
		name  string
		cfg   evalcfg.Config
		setup func(t *testing.T, root string)
	}{
		{name: "arm missing from config", cfg: evalcfg.Config{}},
		{name: "file at date path", cfg: evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet", Model: "sonnet"}}}, setup: func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "2026-10-11"), []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if c.setup != nil {
				c.setup(t, root)
			}
			err := recordRun(root, "2026-10-11", c.cfg, arms, "abc123", "1.2.3", time.Time{})
			if err == nil || !strings.HasPrefix(err.Error(), "run record:") {
				t.Fatalf("recordRun = %v; want an error starting %q", err, "run record:")
			}
			if c.setup == nil {
				if _, found, rerr := results.ReadRun(root, "2026-10-11"); rerr != nil || found {
					t.Fatalf("ReadRun found %v, %v; want no run.json", found, rerr)
				}
			}
		})
	}
}

func TestMultiArmRunArmsRefusals(t *testing.T) {
	full := evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet", Model: "sonnet"}}}
	noModel := evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet"}}}
	claude := []string{"/opt/eval/bin/claude"}
	cases := []struct {
		name              string
		cfg               evalcfg.Config
		arms              []omrun.Arm
		commit, omVersion string
		want              string
	}{
		{name: "arm missing from config", cfg: full, arms: []omrun.Arm{{Name: "opus", Backend: claude}}, commit: "abc123", omVersion: "1.2.3", want: `"opus" is not in the eval config`},
		{name: "empty model", cfg: noModel, arms: []omrun.Arm{{Name: "sonnet", Backend: claude}}, commit: "abc123", omVersion: "1.2.3", want: `"sonnet" has an unsafe name or no model`},
		{name: "empty backend", cfg: full, arms: []omrun.Arm{{Name: "sonnet"}}, commit: "abc123", omVersion: "1.2.3", want: `"sonnet" has a missing or empty backend entry`},
		{name: "empty commit", cfg: full, arms: []omrun.Arm{{Name: "sonnet", Backend: claude}}, commit: "", omVersion: "1.2.3", want: `"sonnet" has an unsafe name or no model, harness commit`},
		{name: "empty om version", cfg: full, arms: []omrun.Arm{{Name: "sonnet", Backend: claude}}, commit: "abc123", omVersion: "", want: `"sonnet" has an unsafe name or no model, harness commit or om version`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := runArms(c.cfg, c.arms, c.commit, c.omVersion, time.Time{})
			if err == nil || got != nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("runArms = %+v, %v; want a nil slice and an error containing %q", got, err, c.want)
			}
		})
	}
}
