package main

import (
	"strings"
	"testing"
)

func TestReconcile(t *testing.T) {
	cases := []struct {
		ledger, observed float64
		ok               bool
		contains         string
	}{
		{10, 40, true, "untagged"},        // normal: wrapper is a subset of account spend
		{10, 10, true, ""},                // exact
		{10.9, 10, true, ""},              // within 10% tolerance
		{12, 10, false, "ledger exceeds"}, // overcount
		{0, 0, true, ""},
	}
	for _, c := range cases {
		rep, ok := reconcile(c.ledger, c.observed, 0.10)
		if ok != c.ok || (c.contains != "" && !strings.Contains(rep, c.contains)) {
			t.Errorf("%+v: ok=%v rep=%q", c, ok, rep)
		}
	}
}
