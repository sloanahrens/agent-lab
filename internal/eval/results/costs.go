package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// CostsFile is the file, under root/date, holding the hand-entered cost of each
// arm of one eval run.
const CostsFile = "costs.json"

// ReadCosts reads root/date/costs.json, a JSON object mapping an arm name to a
// cost in US dollars. om reports no token usage, so the person running the eval
// records each arm's provider balance difference by hand.
//
// A missing file means no costs were entered: a nil map and a nil error. Any
// other failure is an error naming the path, never a partial map.
func ReadCosts(root, date string) (map[string]float64, error) {
	path := filepath.Join(root, date, CostsFile)
	if !SafeName(date) {
		return nil, fmt.Errorf("results: unsafe date %q in %s", date, path)
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("results: %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var costs map[string]float64
	if err := dec.Decode(&costs); err != nil {
		return nil, fmt.Errorf("results: %s: %w", path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("results: %s: data after the JSON object", path)
	}
	for arm, cost := range costs {
		if !SafeName(arm) {
			return nil, fmt.Errorf("results: %s: unsafe arm %q", path, arm)
		}
		if cost < 0 {
			return nil, fmt.Errorf("results: %s: negative cost %v for arm %q", path, cost, arm)
		}
	}
	return costs, nil
}
