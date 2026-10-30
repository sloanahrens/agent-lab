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

// TestRepoConfigClaudeProviderFailsClosed pins the 10-10 model policy: the
// standard tier names the claude provider, but no Claude provider exists yet
// (its base_url/key_file/key_var are empty), so reading its key must fail
// closed with llm.ErrNoKey rather than return an empty key and a nil error.
func TestRepoConfigClaudeProviderFailsClosed(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "..", "config", "llm.json"))
	if err != nil {
		t.Fatal(err)
	}
	standard, err := c.Tier("standard")
	if err != nil {
		t.Fatal(err)
	}
	if standard.Provider != "claude" {
		t.Fatalf("standard tier provider = %q, want claude", standard.Provider)
	}
	if _, err := ReadKey(c.Providers[standard.Provider]); !errors.Is(err, llm.ErrNoKey) {
		t.Fatalf("ReadKey(claude provider) = %v, want ErrNoKey", err)
	}
}

// TestReadKeyEmptyValueFailsClosed pins the fail-closed contract for an empty
// assignment. A line that assigns the variable nothing, bare and in either quote
// style, must not be read as found: it returns ErrNoKey, never ("", nil), and it is
// the deciding assignment, so a later line holding a real value is not reached.
func TestReadKeyEmptyValueFailsClosed(t *testing.T) {
	const keyVar = "DEEPSEEK_API_KEY"
	laterValue := keyVar + "=sk-real\n"
	for _, tc := range []struct {
		name string
		file string
	}{
		{"bare assignment", keyVar + "=\n"},
		{"double quoted empty", keyVar + "=\"\"\n"},
		{"single quoted empty", keyVar + "=''\n"},
		{"empty then real value", keyVar + "=\n" + laterValue},
		{"double quoted empty then real value", keyVar + "=\"\"\n" + laterValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := filepath.Join(t.TempDir(), "k.env")
			if err := os.WriteFile(f, []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadKey(ProviderCfg{KeyFile: f, KeyVar: keyVar})
			if !errors.Is(err, llm.ErrNoKey) {
				t.Fatalf("ReadKey = (%q, %v), want an empty key and ErrNoKey", got, err)
			}
			if got != "" {
				t.Fatalf("ReadKey = %q, want an empty string", got)
			}
		})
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
