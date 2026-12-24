package main

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestCheckVerifyLogDir(t *testing.T) {
	t.Parallel()
	perr := errors.New("denied")
	for _, r := range []struct {
		name, dir string
		probe     func(string) error
		want      error
	}{
		{"empty", "", func(string) error { t.Error("probe called for empty dir"); return nil }, nil},
		{"writable", t.TempDir(), probeVerifyLogDir, nil},
		{"failing probe", "/no/such/worklog", func(string) error { return perr }, perr},
		{"missing dir", t.TempDir() + "/missing", probeVerifyLogDir, os.ErrNotExist},
	} {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			err := checkVerifyLogDir(r.dir, r.probe)
			if !errors.Is(err, r.want) || (r.want != nil && (!strings.Contains(err.Error(), r.dir) || !strings.Contains(err.Error(), "cluster Job"))) {
				t.Fatalf("%s: err = %v, want %v naming %s and cluster Job", r.name, err, r.want, r.dir)
			}
		})
	}
}

func TestCorpusYesRefusesUnwritableLogDir(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const dir = "/cluster/not-writable"
	h.write(h.cfg, strings.Replace(evalConfigJSON, `"seed": 7`, `"verify_log_dir": "`+dir+`", "seed": 7`, 1))
	probed := 0
	h.d.ProbeDir = func(string) error { probed++; return errors.New("read-only") }
	if code := h.eval(h.corpusArgs()...); code != 2 || probed != 0 || !strings.Contains(h.stdout.String(), dir) {
		t.Fatalf("plan: exit %d, probed %d, stdout %q", code, probed, h.stdout.String())
	}
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 || !strings.Contains(h.stderr.String(), dir) || !strings.Contains(h.stderr.String(), "cluster Job") || probed != 1 || len(h.fake.Calls())+len(h.verify.Calls()) != 0 {
		t.Fatalf("exit %d stderr %q probed %d; want 2 naming %s as a cluster Job with no commands", code, h.stderr.String(), probed, dir)
	}
	for _, p := range []string{h.manifestPath(), h.progressPath()} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s written after refusal", p)
		}
	}
}
