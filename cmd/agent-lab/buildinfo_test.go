package main

import (
	"runtime/debug"
	"testing"
)

func TestMultiArmCommitHarnessCommit(t *testing.T) {
	tests := []struct {
		name     string
		settings []debug.BuildSetting
		want     string
	}{
		{"revision", []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}}, "abc123"},
		{"dirty", []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}, {Key: "vcs.revision", Value: "abc123"}}, "abc123-dirty"},
		{"not dirty", []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}, {Key: "vcs.modified", Value: "false"}}, "abc123"},
		{"no revision", []debug.BuildSetting{{Key: "vcs.modified", Value: "true"}}, "unknown"},
		{"empty revision", []debug.BuildSetting{{Key: "vcs.revision", Value: ""}}, "unknown"},
		{"nil settings", nil, "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := harnessCommit(tt.settings); got != tt.want {
				t.Errorf("harnessCommit(%v) = %q, want %q", tt.settings, got, tt.want)
			}
		})
	}
}
