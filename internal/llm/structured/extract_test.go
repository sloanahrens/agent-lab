package structured

import "testing"

func TestExtractJSONObject(t *testing.T) {
	ok := map[string]string{
		`{"a":1}`:                         `{"a":1}`,
		"```json\n{\"a\":1}\n```":         `{"a":1}`,
		"Here you go:\n{\"a\":{\"b\":2}}": `{"a":{"b":2}}`,
		`{"s":"brace } in string"}`:       `{"s":"brace } in string"}`,
		`{"s":"quote \" and }"}`:          `{"s":"quote \" and }"}`,
	}
	for in, want := range ok {
		got, err := ExtractJSONObject(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{``, `no json`, `{"a":1`, `{"a":1} {"b":2}`, `{"a":1} trailing`} {
		if _, err := ExtractJSONObject(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}
