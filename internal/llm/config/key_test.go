package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "k.env")
	os.WriteFile(f, []byte("# c\nexport OTHER=1\nDEEPSEEK_API_KEY=\"sk-abc\"\n"), 0o600)
	got, err := ReadKey(ProviderCfg{KeyFile: f, KeyVar: "DEEPSEEK_API_KEY"})
	if err != nil || got != "sk-abc" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadKeyFailsClosed(t *testing.T) {
	for name, p := range map[string]ProviderCfg{
		"missing file": {KeyFile: "/nonexistent/k.env", KeyVar: "X"},
		"no key file":  {},
	} {
		if _, err := ReadKey(p); !errors.Is(err, llm.ErrNoKey) {
			t.Errorf("%s: err = %v, want ErrNoKey", name, err)
		}
	}
	f := filepath.Join(t.TempDir(), "k.env")
	os.WriteFile(f, []byte("OTHER=1\n"), 0o600)
	if _, err := ReadKey(ProviderCfg{KeyFile: f, KeyVar: "DEEPSEEK_API_KEY"}); !errors.Is(err, llm.ErrNoKey) {
		t.Errorf("var absent: err = %v", err)
	}
}
