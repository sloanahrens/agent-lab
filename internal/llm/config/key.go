package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// ReadKey reads p.KeyVar from the env-style file p.KeyFile. It is the only
// place in agent-lab that reads a secret. Any failure wraps llm.ErrNoKey so
// callers fail closed. The value is never logged or included in an error.
func ReadKey(p ProviderCfg) (string, error) {
	if p.KeyFile == "" || p.KeyVar == "" {
		return "", fmt.Errorf("%w: provider has no key_file/key_var", llm.ErrNoKey)
	}
	path := p.KeyFile
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: no home dir", llm.ErrNoKey)
		}
		path = filepath.Join(home, path[2:])
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%w: cannot open key file", llm.ErrNoKey)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimPrefix(strings.TrimSpace(sc.Text()), "export ")
		if v, ok := strings.CutPrefix(line, p.KeyVar+"="); ok {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if v == "" {
				break
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: %s not found in key file", llm.ErrNoKey, p.KeyVar)
}
