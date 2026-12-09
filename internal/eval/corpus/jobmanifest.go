package corpus

import (
	"fmt"
	"strings"
)

// CheckJobManifest refuses a Kubernetes manifest whose container image lines
// are not registry digests or whose imagePullPolicy cannot pull. It scans the
// text line by line, reports the first problem in file order with its 1-based
// line number where a line is at fault, and reads only manifest. A manifest
// with an image line and no imagePullPolicy is accepted: the Kubernetes
// default for a digest is IfNotPresent.
func CheckJobManifest(manifest []byte) error {
	sawImage := false
	for i, line := range strings.Split(string(manifest), "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		switch {
		case strings.HasPrefix(trimmed, "- image:"):
			if err := checkManifestImage(trimmed[len("- image:"):], i+1); err != nil {
				return err
			}
			sawImage = true
		case strings.HasPrefix(trimmed, "image:"):
			if err := checkManifestImage(trimmed[len("image:"):], i+1); err != nil {
				return err
			}
			sawImage = true
		case strings.HasPrefix(trimmed, "imagePullPolicy:"):
			policy := manifestValue(trimmed[len("imagePullPolicy:"):])
			if policy != "IfNotPresent" && policy != "Always" {
				return fmt.Errorf("corpus: manifest line %d: imagePullPolicy %q: want IfNotPresent or Always", i+1, policy)
			}
		}
	}
	if !sawImage {
		return fmt.Errorf("corpus: manifest has no container image line")
	}
	return nil
}

func checkManifestImage(rest string, line int) error {
	if err := ValidateImageRef(manifestValue(rest)); err != nil {
		return fmt.Errorf("corpus: manifest line %d: %w", line, err)
	}
	return nil
}

// manifestValue returns a YAML scalar's value: surrounding whitespace removed,
// one pair of matching quotes dropped, and a trailing comment after it ignored.
func manifestValue(rest string) string {
	v := strings.TrimSpace(rest)
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[1 : end+1]
		}
		return v
	}
	if end := strings.IndexByte(v, '#'); end >= 0 {
		v = strings.TrimSpace(v[:end])
	}
	return v
}
