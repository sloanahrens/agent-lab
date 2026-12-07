package execx

import "strings"

// keptVars names the environment variables a verify command may inherit, by
// exact name. Scrub drops every other entry.
var keptVars = map[string]struct{}{
	"PATH": {}, "HOME": {}, "TMPDIR": {}, "SHELL": {}, "USER": {},
	"LOGNAME": {}, "LANG": {}, "LC_ALL": {}, "LC_CTYPE": {},
	"GOCACHE": {}, "GOMODCACHE": {}, "GOPATH": {}, "GOFLAGS": {},
	"GOTOOLCHAIN": {}, "GOPROXY": {}, "GOSUMDB": {}, "GOENV": {},
	"CGO_ENABLED": {}, "CGO_CFLAGS": {}, "CGO_CPPFLAGS": {}, "CGO_LDFLAGS": {},
}

// Scrub returns the entries of environ whose name is one of keptVars, in their
// original order. It keeps exactly PATH, HOME, TMPDIR, SHELL, USER, LOGNAME,
// LANG, LC_ALL, LC_CTYPE, GOCACHE, GOMODCACHE, GOPATH, GOFLAGS, GOTOOLCHAIN,
// GOPROXY, GOSUMDB, GOENV, CGO_ENABLED, CGO_CFLAGS, CGO_CPPFLAGS and
// CGO_LDFLAGS, and drops every other entry, so a verify command that runs
// mutated code inherits no town, Docker, cluster or credential variable. An
// entry with no "=" is judged by the whole entry as its name. It reads nothing
// from the process: the caller passes the environment.
func Scrub(environ []string) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		if !keptName(entry) {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// keptName reports whether entry names a variable Scrub keeps. An entry with
// no "=" is all name.
func keptName(entry string) bool {
	name := entry
	if i := strings.IndexByte(entry, '='); i >= 0 {
		name = entry[:i]
	}
	_, ok := keptVars[name]
	return ok
}
