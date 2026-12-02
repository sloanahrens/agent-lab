package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/evalcfg"
	"github.com/sloanahrens/agent-lab/internal/eval/omrun"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

var runArmsCfg = evalcfg.Config{Arms: []evalcfg.ArmConfig{{Name: "sonnet", Model: "sonnet"}, {Name: "flash", Model: "deepseek-flash"}}}
var runArmsStart = time.Date(2026, 10, 11, 12, 30, 0, 0, time.FixedZone("UTC+1", 3600))

func TestMultiArmRunArmsBuilds(t *testing.T) {
	arms := []omrun.Arm{{Name: "flash", Backend: []string{"/home/u/bin/flash", "-p"}}, {Name: "sonnet", Backend: []string{"/home/u/bin/claude", "-p"}}}
	got, err := runArms(runArmsCfg, arms, "abc123", "1.2.3", runArmsStart)
	if err != nil {
		t.Fatal(err)
	}
	want := []results.RunArm{
		{Name: "flash", Model: "deepseek-flash", Backend: []string{"/home/u/bin/flash", "-p"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
		{Name: "sonnet", Model: "sonnet", Backend: []string{"/home/u/bin/claude", "-p"}, HarnessCommit: "abc123", OmVersion: "1.2.3", Started: "2026-10-11T11:30:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMultiArmRunArmsRefusals(t *testing.T) {
	cases := []struct {
		name              string
		arms              []omrun.Arm
		commit, omVersion string
		want              string
	}{
		{name: "arm missing from config", arms: []omrun.Arm{{Name: "opus", Backend: []string{"claude"}}}, commit: "abc123", omVersion: "1.2.3", want: `"opus" is not in the eval config`},
		{name: "empty commit", arms: []omrun.Arm{{Name: "sonnet", Backend: []string{"claude"}}}, commit: "", omVersion: "1.2.3", want: `"sonnet" has an unsafe name or no model, harness commit`},
		{name: "empty om version", arms: []omrun.Arm{{Name: "sonnet", Backend: []string{"claude"}}}, commit: "abc123", omVersion: "", want: `"sonnet" has an unsafe name or no model, harness commit or om version`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := runArms(runArmsCfg, c.arms, c.commit, c.omVersion, runArmsStart)
			if err == nil {
				t.Fatalf("runArms accepted the case: %+v", got)
			}
			if got != nil {
				t.Errorf("runArms returned a slice with an error: %+v", got)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not say %q", err, c.want)
			}
		})
	}
}
