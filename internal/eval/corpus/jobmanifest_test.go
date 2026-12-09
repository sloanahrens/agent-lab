package corpus

import (
	"strings"
	"testing"
)

// jobManifest renders a Job whose container image is on line 7 and whose
// imagePullPolicy, when policy is not empty, is on line 8.
func jobManifest(image, policy string) string {
	m := "kind: Job\nspec:\n  template:\n    spec:\n      containers:\n        - name: app\n"
	m += "          image: " + image + "\n"
	if policy != "" {
		m += "          imagePullPolicy: " + policy + "\n"
	}
	return m
}

func TestCheckJobManifest(t *testing.T) {
	t.Parallel()
	const digest = "registry.example.com/team/app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const tag = "registry.example.com/team/app:latest"
	twoImages := "kind: Job\nspec:\n  template:\n    spec:\n      containers:\n" +
		"        - name: first\n          image: " + digest + "\n" +
		"        - name: second\n          image: " + tag + "\n"
	rows := []struct{ name, manifest, want string }{
		{"digest image with IfNotPresent", jobManifest(digest, "IfNotPresent"), ""},
		{"digest image with no pull policy", jobManifest(digest, ""), ""},
		{"quoted values with trailing comments", jobManifest(`"`+digest+`" # pinned`, `"Always" # pull`), ""},
		{"tag image", jobManifest(tag, "IfNotPresent"), "line 7"},
		{"imagePullPolicy Never", jobManifest(digest, "Never"), "line 8"},
		{"unknown imagePullPolicy", jobManifest(digest, "Sometimes"), "line 8"},
		{"no image line", "kind: Job\nmetadata:\n  name: review\n", "no container image"},
		{"second image is a tag", twoImages, "line 9"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			err := CheckJobManifest([]byte(r.manifest))
			if r.want == "" {
				if err != nil {
					t.Fatalf("CheckJobManifest(%q) = %v, want nil", r.manifest, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("CheckJobManifest(%q) = nil, want an error naming %q", r.manifest, r.want)
			}
			if !strings.Contains(err.Error(), r.want) {
				t.Fatalf("error %q does not name %q", err, r.want)
			}
		})
	}
}
