package structured

import (
	"errors"
	"strings"
)

// ExtractJSONObject strips code fences, then returns the single top-level
// JSON object in text. Text before the first '{' is ignored; anything other
// than whitespace after the object's closing brace is an error. This mirrors
// om's unfence plus extractSingleJSONObject (copied, not shared, because
// agent-lab cannot import om's internal packages).
func ExtractJSONObject(text string) (string, error) {
	s := strings.TrimSpace(text)
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if j := strings.LastIndex(rest, "```"); j >= 0 {
			rest = rest[:j]
		}
		s = strings.TrimSpace(rest)
	}
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", errors.New("no JSON object found")
	}
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		switch {
		case inStr:
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				if strings.TrimSpace(s[i+1:]) != "" {
					return "", errors.New("extra content after JSON object")
				}
				return s[start : i+1], nil
			}
		}
	}
	return "", errors.New("unterminated JSON object")
}
