package mutate

import (
	"bytes"
	"fmt"
)

// Apply returns a copy of src with the span src[offset:offset+len(orig)]
// replaced by repl. It fails unless that span is exactly orig, so a recorded
// mutation can only be replayed against the source it was derived from.
func Apply(src []byte, offset int, orig, repl string) ([]byte, error) {
	if orig == "" {
		return nil, fmt.Errorf("mutate: empty orig at offset %d", offset)
	}
	end := offset + len(orig)
	if offset < 0 || end > len(src) {
		return nil, fmt.Errorf("mutate: span %d..%d outside source of %d bytes", offset, end, len(src))
	}
	if got := string(src[offset:end]); got != orig {
		return nil, fmt.Errorf("mutate: source at offset %d is %q, not %q", offset, got, orig)
	}
	out := make([]byte, 0, len(src)-len(orig)+len(repl))
	out = append(out, src[:offset]...)
	out = append(out, repl...)
	out = append(out, src[end:]...)
	return out, nil
}

// lineOf returns the 1-based line of byte offset off in src.
func lineOf(src []byte, off int) int {
	return bytes.Count(src[:off], []byte("\n")) + 1
}
