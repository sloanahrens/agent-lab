package execx

import (
	"reflect"
	"testing"
)

func TestScrubKeepsKeptNameWithItsValue(t *testing.T) {
	t.Parallel()
	rows := []string{
		"PATH=/bin", "HOME=/srv/u", "TMPDIR=/tmp", "SHELL=/bin/sh", "USER=u",
		"LOGNAME=u", "LANG=en_US.UTF-8", "LC_ALL=C", "LC_CTYPE=C.UTF-8",
		"GOCACHE=/cache", "GOMODCACHE=/mod", "GOPATH=/go", "GOFLAGS=-mod=mod",
		"GOTOOLCHAIN=go1.24", "GOPROXY=off", "GOSUMDB=sum", "GOENV=off",
		"CGO_ENABLED=1", "CGO_CFLAGS=-O2", "CGO_CPPFLAGS=-I/x", "CGO_LDFLAGS=-L/x",
		"TMPDIR",
	}
	for _, entry := range rows {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			if got := Scrub([]string{entry}); !reflect.DeepEqual(got, []string{entry}) {
				t.Fatalf("Scrub(%q) = %v, want it kept with its value", entry, got)
			}
		})
	}
}

func TestScrubDropsEveryOtherName(t *testing.T) {
	t.Parallel()
	rows := []string{
		"UNKNOWN_VAR=x", "GH_TOKEN=t", "GOOGLE_APPLICATION_CREDENTIALS=/k.json",
		"AWS_SECRET_ACCESS_KEY=s", "PULUMI_CONFIG_PASSPHRASE=p", "OPENAI_API_KEY=k",
		"GT_TOWN_ROOT=/town", "BEADS_ACTOR=flask", "KUBECONFIG=/kube", "GOCACHEPROG=x",
		"PATHX=/bin", "BARE_ENTRY",
		"DOCKER_HOST=d", "DOCKER_CONTEXT=c", "DOCKER_CONFIG=/c",
		"XDG_CONFIG_HOME=/x", "XDG_DATA_HOME=/x", "XDG_STATE_HOME=/x", "XDG_CACHE_HOME=/x",
		"XDG_RUNTIME_DIR=/x", "TMUX=t", "TMUX_PANE=p", "TMUX_TMPDIR=/t",
		"CLAUDE_CONFIG_DIR=/c", "ANTHROPIC_API_KEY=k", "ANTHROPIC_AUTH_TOKEN=t",
		"DEEPSEEK_API_KEY=k", "FORGEJO_TOKEN=t", "SSH_AUTH_SOCK=/s",
		"GT_ROOT=/r", "GT_DOLT_PORT=3307", "BD_ACTOR=a", "BEADS_DIR=/b", "BEADS_DOLT_PORT=3307",
	}
	for _, entry := range rows {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			if got := Scrub([]string{entry}); len(got) != 0 {
				t.Fatalf("Scrub(%q) = %v, want it dropped", entry, got)
			}
		})
	}
}

func TestScrubKeepsKeptEntriesInOrder(t *testing.T) {
	t.Parallel()
	in := []string{"SHELL=/bin/sh", "GH_TOKEN=t", "TMPDIR=/tmp", "GT_FOO=1", "PATH=/bin"}
	want := []string{"SHELL=/bin/sh", "TMPDIR=/tmp", "PATH=/bin"}
	if got := Scrub(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("Scrub(%v) = %v, want %v", in, got, want)
	}
}

func TestScrubKeepsKeptValueContainingEqualsWhole(t *testing.T) {
	t.Parallel()
	entry := "GOFLAGS=-mod=mod"
	if got := Scrub([]string{"GH_TOKEN=t", entry}); !reflect.DeepEqual(got, []string{entry}) {
		t.Fatalf("Scrub([%q]) = %v, want %q kept whole", entry, got, entry)
	}
}
