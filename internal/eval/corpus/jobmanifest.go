package corpus

import (
	"fmt"
	"strings"
)

// CheckJobManifest refuses a Kubernetes manifest whose container image lines
// are not registry digests or whose imagePullPolicy cannot pull. It returns the
// first problem in file order with its 1-based line number where a line is at
// fault. A digest image with no imagePullPolicy is accepted: the Kubernetes
// default is IfNotPresent.
func CheckJobManifest(manifest []byte) error {
	sawImage := false
	for i, line := range strings.Split(string(manifest), "\n") {
		for _, kv := range manifestKeys(line) {
			switch kv.key {
			case "image":
				sawImage = true
				if err := ValidateImageRef(kv.value); err != nil {
					return fmt.Errorf("corpus: manifest line %d: %w", i+1, err)
				}
			case "imagePullPolicy":
				if kv.value != "IfNotPresent" && kv.value != "Always" {
					return fmt.Errorf("corpus: manifest line %d: imagePullPolicy %q: want IfNotPresent or Always", i+1, kv.value)
				}
			}
		}
	}
	if !sawImage {
		return fmt.Errorf("corpus: manifest has no container image line")
	}
	return nil
}

type manifestKeyValue struct{ key, value string }

// manifestKeys returns the image and imagePullPolicy keys a line sets, in
// order. Leading whitespace and sequence "-" markers are ignored, and a flow or
// JSON mapping is read by its comma-separated entries, so "- image:", "-  image:",
// {image: ...} and {"image": "..."} are all scanned. A line whose first non-space
// text is # is a comment and sets nothing.
func manifestKeys(line string) []manifestKeyValue {
	body := strings.TrimLeft(line, "- \t")
	if body == "" || body[0] == '#' {
		return nil
	}
	if kv, ok := keyValue(body); ok {
		return []manifestKeyValue{kv}
	}
	i := strings.IndexByte(body, '{')
	if i < 0 {
		return nil
	}
	entries := strings.NewReplacer("{", "", "}", "", "[", "", "]", "").Replace(body[i:])
	var kvs []manifestKeyValue
	for _, entry := range strings.Split(entries, ",") {
		if kv, ok := keyValue(entry); ok {
			kvs = append(kvs, kv)
		}
	}
	return kvs
}

// keyValue reads s as one key and its value when the key is image or
// imagePullPolicy. The key may be quoted, as JSON spells it.
func keyValue(s string) (manifestKeyValue, bool) {
	key, rest, ok := strings.Cut(strings.TrimSpace(s), ":")
	key = strings.Trim(key, `"'`)
	if !ok || (key != "image" && key != "imagePullPolicy") {
		return manifestKeyValue{}, false
	}
	return manifestKeyValue{key: key, value: manifestValue(rest)}, true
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
