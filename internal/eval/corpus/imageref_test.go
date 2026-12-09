package corpus

import (
	"strconv"
	"strings"
	"testing"
)

func TestValidateImageRef(t *testing.T) {
	t.Parallel()
	const hex64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const reg = "registry.example.com"
	const at = "@sha256:"
	rows := []struct{ name, ref, want string }{
		{"host with port and two-part path", reg + ":5000/team/app" + at + hex64, ""},
		{"host with a dot and one-part path", reg + "/app" + at + hex64, ""},
		{"empty", "", "empty"},
		{"bare name without a digest", reg + "/app", at},
		{"tag without a digest", reg + "/team/app:latest", at},
		{"63-character digest", reg + "/app" + at + hex64[:63], "64 characters"},
		{"65-character digest", reg + "/app" + at + hex64 + "0", "64 characters"},
		{"uppercase hex digest", reg + "/app" + at + "A" + hex64[1:], "uppercase"},
		{"lowercase non-hex digest", reg + "/app" + at + "g" + hex64[1:], "non-hex"},
		{"no slash before the digest", reg + at + hex64, "registry host"},
		{"first element without a dot or colon", "myapp/app" + at + hex64, "registry host"},
		{"tag and digest", reg + "/app:v1" + at + hex64, "tag and a digest"},
		{"invalid host character", "reg!stry.io/app" + at + hex64, "registry host has an invalid character"},
		{"non-numeric port", reg + ":abc/app" + at + hex64, "registry host has an invalid character"},
		{"whitespace", reg + "/app " + at + hex64, "whitespace"},
		{"control character", reg + "/app\x00" + at + hex64, "control"},
		{"uppercase path element", reg + "/App" + at + hex64, "repository path"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateImageRef(r.ref)
			if r.want == "" {
				if err != nil {
					t.Fatalf("ValidateImageRef(%q) = %v, want nil", r.ref, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateImageRef(%q) = nil, want an error naming %q", r.ref, r.want)
			}
			if !strings.Contains(err.Error(), r.want) {
				t.Fatalf("error %q does not name the rule %q", err, r.want)
			}
			if !strings.Contains(err.Error(), strconv.Quote(r.ref)) {
				t.Fatalf("error %q does not name the reference %q", err, r.ref)
			}
		})
	}
}
