package score

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDropRule(t *testing.T) {
	t.Parallel()
	base := Rates{RecallStrict: 0.80, FalseReject: 0.10, SeededBlocked: 0.90}
	nan := math.NaN()
	for _, tc := range []struct {
		name, mention string
		base          *Rates
		cur           Rates
		drop          bool
	}{
		{"unchanged", "", nil, base, false},
		{"better", "", nil, Rates{RecallStrict: 0.90, FalseReject: 0.05}, false},
		{"seeded blocked falls", "", nil, Rates{RecallStrict: 0.80, FalseReject: 0.10, SeededBlocked: 0}, false},
		{"recall 0.09 below", "", nil, Rates{RecallStrict: 0.71, FalseReject: 0.10}, false},
		{"recall exactly 0.10 below", "strict recall", nil, Rates{RecallStrict: 0.70, FalseReject: 0.10}, true},
		{"recall 0.11 below", "strict recall", nil, Rates{RecallStrict: 0.69, FalseReject: 0.10}, true},
		{"false reject 0.06 above", "", nil, Rates{RecallStrict: 0.80, FalseReject: 0.16}, false},
		{"false reject exactly 0.07 above", "false-reject", nil, Rates{RecallStrict: 0.80, FalseReject: 0.17}, true},
		{"false reject 0.08 above", "false-reject", nil, Rates{RecallStrict: 0.80, FalseReject: 0.18}, true},
		{"both limits", "strict recall", nil, Rates{RecallStrict: 0.70, FalseReject: 0.17}, true},
		{"NaN recall", "invalid", nil, Rates{RecallStrict: nan, FalseReject: 0.10}, true},
		{"NaN false reject", "invalid", nil, Rates{RecallStrict: 0.80, FalseReject: nan}, true},
		{"NaN seeded blocked", "invalid", nil, Rates{RecallStrict: 0.80, FalseReject: 0.10, SeededBlocked: nan}, true},
		{"recall above 1", "invalid", nil, Rates{RecallStrict: 1.1, FalseReject: 0.10}, true},
		{"negative false reject", "invalid", nil, Rates{RecallStrict: 0.80, FalseReject: -0.1}, true},
		{"seeded blocked above 1", "invalid", nil, Rates{RecallStrict: 0.80, FalseReject: 0.10, SeededBlocked: 1.5}, true},
		{"NaN baseline recall", "invalid", &Rates{RecallStrict: nan, FalseReject: 0.10}, Rates{RecallStrict: 0.80, FalseReject: 0.10}, true},
		{"baseline reject above 1", "invalid", &Rates{RecallStrict: 0.80, FalseReject: 1.5}, Rates{RecallStrict: 0.80, FalseReject: 0.10}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := base
			if tc.base != nil {
				b = *tc.base
			}
			drop, reason := Drop(b, tc.cur)
			if drop != tc.drop || (reason == "") != !drop || !strings.Contains(reason, tc.mention) {
				t.Fatalf("Drop = %v, %q; want drop %v mentioning %q", drop, reason, tc.drop, tc.mention)
			}
		})
	}
	// 0.9 - 0.8 is 0.09999999999999998 in float: still exactly 10 points.
	if drop, reason := Drop(Rates{RecallStrict: 0.9}, Rates{RecallStrict: 0.8}); !drop || !strings.Contains(reason, "strict recall") {
		t.Errorf("0.9 to 0.8: Drop = %v, %q; want a 10-point recall drop", drop, reason)
	}
	if drop, reason := Drop(Rates{FalseReject: 0.1}, Rates{FalseReject: 0.17}); !drop || !strings.Contains(reason, "false-reject") {
		t.Errorf("0.1 to 0.17: Drop = %v, %q; want a 7-point false-reject rise", drop, reason)
	}
}

func TestDropRuleBaselineFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "baseline.json")
	if rec, exists, err := ReadBaseline(path); err != nil || exists || rec != (BaselineRecord{}) {
		t.Fatalf("absent file: %+v, %v, %v; want zero, false, nil", rec, exists, err)
	}
	rec := BaselineRecord{Date: "2026-11-01", Arm: "haiku", Threshold: 0.75,
		Rates: Rates{RecallStrict: 0.9, FalseReject: 0.05, SeededBlocked: 0.95}}
	if err := WriteBaseline(path, rec); err != nil {
		t.Fatal(err)
	}
	if got, exists, err := ReadBaseline(path); err != nil || !exists || got != rec {
		t.Fatalf("round trip = %+v, %v, %v; want %+v", got, exists, err, rec)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != "baseline.json" {
		t.Fatalf("after write dir has %v, %v; want only baseline.json (atomic write leaves no temp)", entries, err)
	}
	if err := WriteBaseline(path, BaselineRecord{Date: "../x", Arm: "haiku", Threshold: 0.75}); err == nil {
		t.Fatalf("WriteBaseline accepted an invalid record over an existing file")
	}
	if got, exists, err := ReadBaseline(path); err != nil || !exists || got != rec {
		t.Fatalf("after failed write = %+v, %v, %v; want the old record intact", got, exists, err)
	}
	for name, bad := range map[string]BaselineRecord{
		"unsafe date":       {Date: "../x", Arm: "haiku", Threshold: 0.75},
		"unsafe arm":        {Date: "2026-11-01", Arm: "a/b", Threshold: 0.75},
		"empty arm":         {Date: "2026-11-01", Threshold: 0.75},
		"zero threshold":    {Date: "2026-11-01", Arm: "haiku", Threshold: 0},
		"threshold above 1": {Date: "2026-11-01", Arm: "haiku", Threshold: 1.5},
		"NaN threshold":     {Date: "2026-11-01", Arm: "haiku", Threshold: math.NaN()},
		"recall above one":  {Date: "2026-11-01", Arm: "haiku", Threshold: 0.75, Rates: Rates{RecallStrict: 1.1}},
		"negative reject":   {Date: "2026-11-01", Arm: "haiku", Threshold: 0.75, Rates: Rates{FalseReject: -0.1}},
		"NaN seeded":        {Date: "2026-11-01", Arm: "haiku", Threshold: 0.75, Rates: Rates{SeededBlocked: math.NaN()}},
		"negative repeats":  {Date: "2026-11-01", Arm: "haiku", Threshold: 0.75, Repeats: -1},
	} {
		if err := WriteBaseline(filepath.Join(dir, "bad.json"), bad); err == nil {
			t.Errorf("%s: WriteBaseline accepted %+v", name, bad)
		}
	}
	good := `{"date":"2026-11-01","arm":"haiku","threshold":0.75,"recall_strict":0.9,"false_reject_rate":0,"seeded_blocked_rate":0}`
	for name, body := range map[string]string{
		"malformed":     `{`,
		"unknown field": strings.TrimSuffix(good, "}") + `,"extra":1}`,
		"trailing":      good + ` {}`,
		"invalid":       strings.Replace(good, `0.75`, `2`, 1),
	} {
		p := filepath.Join(dir, "bad-read.json")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if rec, exists, err := ReadBaseline(p); err == nil || exists || rec != (BaselineRecord{}) {
			t.Errorf("%s: ReadBaseline accepted %q", name, body)
		}
	}
	if _, _, err := ReadBaseline(dir); err == nil {
		t.Errorf("unreadable path (a directory): ReadBaseline returned nil error")
	}
}
