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
	costs, err := decodeCosts(b)
	if err != nil {
		return nil, fmt.Errorf("results: %s: %w", path, err)
	}
	return costs, nil
}

// decodeCosts walks the tokens of one JSON object. It refuses anything but an
// object, a duplicate or unsafe arm, a value that is not a non-negative number
// (null included) and data after the object. Walking the tokens, rather than
// decoding into a map, is what catches the duplicate and the null top level.
func decodeCosts(b []byte) (map[string]float64, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, fmt.Errorf("want a JSON object, got %v", tok)
	}
	costs := map[string]float64{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		arm, ok := tok.(string)
		if !ok || !SafeName(arm) {
			return nil, fmt.Errorf("unsafe arm %q", arm)
		}
		if _, dup := costs[arm]; dup {
			return nil, fmt.Errorf("duplicate arm %q", arm)
		}
		var cost *float64
		if err := dec.Decode(&cost); err != nil {
			return nil, fmt.Errorf("arm %q: %w", arm, err)
		}
		if cost == nil || *cost < 0 {
			return nil, fmt.Errorf("arm %q: want a non-negative number", arm)
		}
		costs[arm] = *cost
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the JSON object")
	}
	return costs, nil
}
