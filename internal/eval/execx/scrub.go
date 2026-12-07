package execx

import "strings"

// scrubbedExact names the environment variables a verify command may not
// inherit, beyond the GT_, BD_ and BEADS_ prefixes.
var scrubbedExact = map[string]struct{}{
	"DOCKER_HOST": {}, "DOCKER_CONTEXT": {}, "DOCKER_CONFIG": {}, "KUBECONFIG": {},
	"XDG_CONFIG_HOME": {}, "XDG_DATA_HOME": {}, "XDG_STATE_HOME": {}, "XDG_CACHE_HOME": {},
	"XDG_RUNTIME_DIR": {}, "TMUX": {}, "TMUX_PANE": {}, "TMUX_TMPDIR": {},
	"CLAUDE_CONFIG_DIR": {}, "ANTHROPIC_API_KEY": {}, "ANTHROPIC_AUTH_TOKEN": {},
	"DEEPSEEK_API_KEY": {}, "FORGEJO_TOKEN": {}, "SSH_AUTH_SOCK": {},
}

// Scrub returns the entries of environ that a verify command may inherit, in
// their original order. It drops the town, beads, Docker, cluster, terminal,
// editor and credential variables and keeps everything else. It reads nothing
// from the process: the caller passes the environment.
func Scrub(environ []string) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		if scrubbed(entry) {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// scrubbed reports whether entry names a variable Scrub drops. An entry with
// no "=" is all name.
func scrubbed(entry string) bool {
	name := entry
	if i := strings.IndexByte(entry, '='); i >= 0 {
		name = entry[:i]
	}
	if strings.HasPrefix(name, "GT_") || strings.HasPrefix(name, "BD_") || strings.HasPrefix(name, "BEADS_") {
		return true
	}
	_, ok := scrubbedExact[name]
	return ok
}
