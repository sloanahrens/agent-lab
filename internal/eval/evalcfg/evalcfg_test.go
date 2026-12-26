package evalcfg

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

const shipped = "../../../config/eval.json"

func loadShipped(t *testing.T) Config {
	t.Helper()
	c, err := Load(shipped)
	if err != nil {
		t.Fatalf("shipped config: %v", err)
	}
	return c
}

func TestShippedConfigLoads(t *testing.T) {
	c := loadShipped(t)
	want := []string{"haiku", "flash", "pro", "sonnet", "kimi"}
	if len(c.Arms) != len(want) {
		t.Fatalf("arms = %+v", c.Arms)
	}
	for i, name := range want {
		if c.Arms[i].Name != name {
			t.Fatalf("arms = %+v, want names %v in order", c.Arms, want)
		}
	}
	if c.Baseline != "haiku" {
		t.Fatalf("baseline = %q, want %q", c.Baseline, "haiku")
	}
	// The shipped verify_cmd is the one the frozen om-review corpus was built
	// with (al-jb5): a shell wrapper around make gate-test.
	if v := c.VerifyCmd; len(v) != 3 || !reflect.DeepEqual(v[:2], []string{"sh", "-ec"}) || !strings.Contains(v[2], "make gate-test") || !strings.Contains(v[2], "signal: killed") || !strings.Contains(v[2], "rc=137") {
		t.Fatalf("verify_cmd = %v", c.VerifyCmd)
	}
	if c.Seed != 20261202 || c.Seeded != 60 || c.OmDepth != "standard" {
		t.Fatalf("unexpected values: %+v", c)
	}
	if c.VerifyLogDir != "/work" {
		t.Fatalf("verify_log_dir = %q, want %q", c.VerifyLogDir, "/work")
	}
}

// TestShippedBarValues pins the bar fixed before the eval ran: 10 and 5 points
// to recommend, 20 and 10 points to stay, with the 5% timeout ceiling of the
// 12-10 ruling (al-0o7).
func TestShippedBarValues(t *testing.T) {
	t.Parallel()
	want := score.Bar{RecallMargin: 0.10, FalseRejectMargin: 0.05, StayRecallGap: 0.20, StayFalseRejectGap: 0.10, MaxTimeoutRate: 0.05}
	if got := loadShipped(t).ScoreBar(); got != want {
		t.Fatalf("ScoreBar = %+v, want %+v", got, want)
	}
}

func TestTimeouts(t *testing.T) {
	c := loadShipped(t)
	if c.OmTimeout() != 300*time.Second || c.VerifyTimeout() != 600*time.Second {
		t.Fatalf("timeouts %v %v", c.OmTimeout(), c.VerifyTimeout())
	}
}

func TestValidateFailures(t *testing.T) {
	cases := map[string]func(c *Config){
		"no arms":              func(c *Config) { c.Arms = nil },
		"dup name":             func(c *Config) { c.Arms[1].Name = "sonnet" },
		"unsafe name":          func(c *Config) { c.Arms[0].Name = "../x" },
		"empty name":           func(c *Config) { c.Arms[0].Name = "" },
		"empty backend":        func(c *Config) { c.Arms[0].Backend = nil },
		"empty element":        func(c *Config) { c.Arms[0].Backend = []string{"a", ""} },
		"empty model":          func(c *Config) { c.Arms[0].Model = "" },
		"empty baseline":       func(c *Config) { c.Baseline = "" },
		"unknown baseline":     func(c *Config) { c.Baseline = "none" },
		"neg tolerance":        func(c *Config) { c.ToleranceLines = -1 },
		"margin below 0":       func(c *Config) { c.Bar.RecallMargin = -0.1 },
		"margin above 1":       func(c *Config) { c.Bar.StayRecallGap = 1.1 },
		"fr margin above 1":    func(c *Config) { c.Bar.FalseRejectMargin = 1.5 },
		"recall > stay":        func(c *Config) { c.Bar.RecallMargin = 0.3 },
		"fr > stay":            func(c *Config) { c.Bar.FalseRejectMargin = 0.2 },
		"timeout rate below 0": func(c *Config) { c.Bar.MaxTimeoutRate = -0.1 },
		"timeout rate above 1": func(c *Config) { c.Bar.MaxTimeoutRate = 1.1 },
		"parallel 0":           func(c *Config) { c.Parallel = 0 },
		"om_bin empty":         func(c *Config) { c.OmBin = "" },
		"bad depth":            func(c *Config) { c.OmDepth = "extreme" },
		"threshold 0":          func(c *Config) { c.OmThreshold = 0 },
		"threshold >1":         func(c *Config) { c.OmThreshold = 1.01 },
		"om timeout 0":         func(c *Config) { c.OmTimeoutSec = 0 },
		"verify timeout 0":     func(c *Config) { c.VerifyTimeoutSec = 0 },
		"verify_cmd nil":       func(c *Config) { c.VerifyCmd = nil },
		"verify_cmd empty":     func(c *Config) { c.VerifyCmd = []string{} },
		"verify_cmd elem":      func(c *Config) { c.VerifyCmd = []string{"make", ""} },
		"seeded 0":             func(c *Config) { c.Seeded = 0 },
		"unmodified 0":         func(c *Config) { c.Unmodified = 0 },
		"min_go_added 0":       func(c *Config) { c.MinGoAdded = 0 },
		"max_per_op neg":       func(c *Config) { c.MaxPerOp = -1 },
		"max_per_op over":      func(c *Config) { c.MaxPerOp = c.Seeded + 1 },
	}
	names := map[string]string{
		"max_per_op neg":  "max_per_op",
		"max_per_op over": "max_per_op",
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := loadShipped(t)
			// Detach slices so a mutation cannot leak between cases.
			c.Arms = append([]ArmConfig(nil), c.Arms...)
			for i := range c.Arms {
				c.Arms[i].Backend = append([]string(nil), c.Arms[i].Backend...)
			}
			mut(&c)
			err := c.Validate()
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if want := names[name]; want != "" && !strings.Contains(err.Error(), want) {
				t.Fatalf("error %q does not name %q", err, want)
			}
		})
	}
}

func TestMaxPerOpLoads(t *testing.T) {
	t.Parallel()
	if got := loadShipped(t).MaxPerOp; got != 45 {
		t.Fatalf("shipped MaxPerOp = %d, want 45 (the om-review corpus quota, al-jb5)", got)
	}
	b, err := os.ReadFile(shipped)
	if err != nil {
		t.Fatal(err)
	}
	capped := strings.Replace(string(b), `"seed"`, `"max_per_op": 1, "seed"`, 1)
	p := filepath.Join(t.TempDir(), "eval.json")
	if err := os.WriteFile(p, []byte(capped), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxPerOp != 1 {
		t.Fatalf("MaxPerOp = %d, want 1", c.MaxPerOp)
	}
}

func TestSpareLoads(t *testing.T) {
	t.Parallel()
	if got := loadShipped(t).Spare; got != 400 {
		t.Fatalf("shipped Spare = %d, want 400 (the om-review corpus run, al-jb5)", got)
	}
	b, err := os.ReadFile(shipped)
	if err != nil {
		t.Fatal(err)
	}
	withSpare := strings.Replace(string(b), `"seed"`, `"spare": 300, "seed"`, 1)
	p := filepath.Join(t.TempDir(), "eval.json")
	if err := os.WriteFile(p, []byte(withSpare), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Spare != 300 {
		t.Fatalf("Spare = %d, want 300", c.Spare)
	}
}

func TestSpareValidates(t *testing.T) {
	t.Parallel()
	c := loadShipped(t)
	c.Spare = -1
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "spare must be >= 0, got -1") {
		t.Fatalf("err = %v, want one naming spare must be >= 0, got -1", err)
	}
}

func TestSkipOpsConfigLoads(t *testing.T) {
	t.Parallel()
	if got := loadShipped(t).SkipOps; !reflect.DeepEqual(got, []string{"invert-cond"}) {
		t.Fatalf("shipped SkipOps = %v, want [invert-cond] (the om-review corpus run, al-jb5)", got)
	}
	b, err := os.ReadFile(shipped)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "eval.json")
	withOps := []byte(strings.Replace(string(b), `"seed"`, `"skip_ops": ["invert-cond"], "seed"`, 1))
	if err := os.WriteFile(p, withOps, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.SkipOps, []string{"invert-cond"}) {
		t.Fatalf("SkipOps = %v, want [invert-cond]", c.SkipOps)
	}
}

func TestSkipOpsConfigRefuses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ops  []string
		want string
	}{
		{[]string{"drop-args"}, "skip_ops[0]: drop-args is not a mutation operation"},
		{[]string{"invert-cond", "invert-cond"}, "skip_ops[1]: invert-cond is listed twice"},
		{[]string{"invert-cond", "drop-err-check", "off-by-one", "drop-assert"}, "skip_ops names every operation, so no mutant could be tried"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.ops, " "), func(t *testing.T) {
			t.Parallel()
			c := loadShipped(t)
			c.SkipOps = tc.ops
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestValidateAcceptsBoundaries(t *testing.T) {
	c := loadShipped(t)
	c.ToleranceLines = 0
	c.OmThreshold = 1
	c.Bar = BarConfig{}
	c.OmDepth = "quick"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.Arms = append(c.Arms, ArmConfig{Name: "third", Model: "third", Backend: []string{"x"}})
	if err := c.Validate(); err != nil {
		t.Fatalf("extra arm: %v", err)
	}
}

// TestMultiArmAnyArmNames checks that arms need not be named sonnet and flash:
// any configured arm may be the baseline.
func TestMultiArmAnyArmNames(t *testing.T) {
	c := loadShipped(t)
	c.Arms = []ArmConfig{
		{Name: "alpha", Model: "alpha-model", Backend: []string{"x"}},
		{Name: "beta", Model: "beta-model", Backend: []string{"y"}},
	}
	c.Baseline = "beta"
	if err := c.Validate(); err != nil {
		t.Fatalf("config with arms named neither sonnet nor flash should load: %v", err)
	}
}

func TestLoadStrict(t *testing.T) {
	b, err := os.ReadFile(shipped)
	if err != nil {
		t.Fatal(err)
	}
	bad := strings.Replace(string(b), `"seed"`, `"bogus": 1, "seed"`, 1)
	p := filepath.Join(t.TempDir(), "eval.json")
	if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(p)
	if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadErrorsNamePath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "eval.json")
	if err := os.WriteFile(p, []byte(`{"parallel": 0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("validation err should name path: %v", err)
	}
	if _, err := Load(p + ".missing"); err == nil {
		t.Fatal("missing file should error")
	}
}

func TestOmArmsTilde(t *testing.T) {
	c := Config{Arms: []ArmConfig{
		{Name: "sonnet", Backend: []string{"~/x", "~", "a~b", "-p", "~/.local/bin/claude", "~user/y"}},
		{Name: "flash", Backend: []string{"/abs", "~/"}},
	}}
	arms, err := c.OmArms("/home/u")
	if err != nil {
		t.Fatal(err)
	}
	want0 := []string{"/home/u/x", "/home/u", "a~b", "-p", "/home/u/.local/bin/claude", "~user/y"}
	if arms[0].Name != "sonnet" || !reflect.DeepEqual(arms[0].Backend, want0) {
		t.Fatalf("arm0 = %+v", arms[0])
	}
	if want1 := []string{"/abs", "/home/u"}; !reflect.DeepEqual(arms[1].Backend, want1) {
		t.Fatalf("arm1 = %+v", arms[1])
	}
	// The config itself is not mutated.
	if c.Arms[0].Backend[0] != "~/x" {
		t.Fatal("OmArms mutated the config")
	}
}

func TestOmArmsNeedsHome(t *testing.T) {
	if _, err := loadShipped(t).OmArms(""); err == nil {
		t.Fatal("empty home should error")
	}
}

func TestPathHonoursEnv(t *testing.T) {
	t.Setenv("AGENT_LAB_EVAL_CONFIG", "")
	if Path() != DefaultPath || DefaultPath != "config/eval.json" {
		t.Fatalf("Path() = %q", Path())
	}
	t.Setenv("AGENT_LAB_EVAL_CONFIG", "/tmp/other.json")
	if Path() != "/tmp/other.json" {
		t.Fatalf("Path() = %q", Path())
	}
}

func TestLoadRejectsTrailingData(t *testing.T) {
	b, err := os.ReadFile(shipped)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "eval.json")
	if err := os.WriteFile(p, append(b, []byte(`{"extra": true}`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("trailing data should error naming the path: %v", err)
	}
}

func TestMinLandedAt(t *testing.T) {
	c := loadShipped(t)
	if c.MinLandedAt != "2026-11-02T00:00:00Z" {
		t.Fatalf("shipped min_landed_at = %q", c.MinLandedAt)
	}
	for _, ok := range []string{"", "2026-10-01T12:00:00Z", "2026-10-01T12:00:00.5+02:00"} {
		c.MinLandedAt = ok
		if err := c.Validate(); err != nil {
			t.Errorf("min_landed_at %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"2026-10-01", "yesterday", "2026-10-01 12:00:00", "2026-13-01T00:00:00Z", " "} {
		c.MinLandedAt = bad
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "min_landed_at") {
			t.Errorf("min_landed_at %q: err = %v", bad, err)
		}
	}
}
