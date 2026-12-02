package results

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeCosts puts body at root/date/costs.json, creating root/date.
func writeCosts(t *testing.T, root, date, body string) string {
	t.Helper()
	dir := filepath.Join(root, date)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, CostsFile)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMultiArmCostsReads(t *testing.T) {
	root := t.TempDir()
	path := writeCosts(t, root, "2026-10-11", `{"flash": 0.42, "kimi": 3.10}`)
	got, err := ReadCosts(root, "2026-10-11")
	if err != nil {
		t.Fatalf("ReadCosts(%s): %v", path, err)
	}
	if len(got) != 2 || got["flash"] != 0.42 || got["kimi"] != 3.10 {
		t.Fatalf("got %v", got)
	}
}

func TestMultiArmCostsMissing(t *testing.T) {
	got, err := ReadCosts(t.TempDir(), "2026-10-11")
	if err != nil || got != nil {
		t.Fatalf("got %v %v, want no costs and no error", got, err)
	}
}

func TestMultiArmCostsRefusals(t *testing.T) {
	root := t.TempDir()
	const date = "2026-10-11"
	rows := []struct{ name, body string }{
		{"malformed", `{"flash": }`},
		{"trailing-data", `{"flash": 0.5}{"kimi": 1}`},
		{"non-number", `{"flash": "0.5"}`},
		{"negative", `{"flash": -0.5}`},
		{"unsafe-arm", `{"../flash": 0.5}`},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			path := writeCosts(t, root, date, row.body)
			got, err := ReadCosts(root, date)
			if err == nil || got != nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("got %v, %v; want an error naming %s", got, err, path)
			}
		})
	}

	t.Run("directory", func(t *testing.T) {
		path := filepath.Join(root, date, CostsFile)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := ReadCosts(root, date)
		if err == nil || got != nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("got %v, %v; want an error naming %s", got, err, path)
		}
	})

	t.Run("unsafe-date", func(t *testing.T) {
		path := filepath.Join(root, "../x", CostsFile)
		got, err := ReadCosts(root, "../x")
		if err == nil || got != nil || !strings.Contains(err.Error(), path) {
			t.Fatalf("got %v, %v; want an error naming %s", got, err, path)
		}
	})
}
