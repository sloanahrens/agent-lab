package execx

import (
	"reflect"
	"testing"
)

func TestScrubDropsTownDockerClusterAndCredentialNames(t *testing.T) {
	t.Parallel()
	rows := []string{
		"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "KUBECONFIG",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"XDG_RUNTIME_DIR", "TMUX", "TMUX_PANE", "TMUX_TMPDIR",
		"CLAUDE_CONFIG_DIR", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
		"DEEPSEEK_API_KEY", "FORGEJO_TOKEN", "SSH_AUTH_SOCK",
		"GT_TOWN_ROOT", "GT_ROOT", "GT_DOLT_PORT",
		"BD_ACTOR", "BEADS_ACTOR", "BEADS_DIR", "BEADS_DOLT_PORT",
	}
	for _, name := range rows {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := Scrub([]string{name + "=value"}); len(got) != 0 {
				t.Fatalf("Scrub kept %q, want it dropped", got)
			}
		})
	}
}

func TestScrubKeepsOtherEntriesInOrder(t *testing.T) {
	t.Parallel()
	in := []string{"PATH=/bin", "GT_FOO=1", "TMPDIR=/tmp", "NOT_GT_X=1", "GOFLAGS=-mod=mod", "BARE_ENTRY"}
	want := []string{"PATH=/bin", "TMPDIR=/tmp", "NOT_GT_X=1", "GOFLAGS=-mod=mod", "BARE_ENTRY"}
	if got := Scrub(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("Scrub(%v) = %v, want %v", in, got, want)
	}
}
