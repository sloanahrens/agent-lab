package main

import "runtime/debug"

// harnessCommit returns the VCS revision the binary was built from, with
// "-dirty" appended when the working tree had uncommitted changes, and
// "unknown" when the build carries no revision so run.json never records an
// empty provenance value.
func harnessCommit(settings []debug.BuildSetting) string {
	var rev string
	modified := false
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = modified || s.Value == "true"
		}
	}
	switch {
	case rev == "":
		return "unknown"
	case modified:
		return rev + "-dirty"
	}
	return rev
}
