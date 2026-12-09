package corpus

import (
	"strings"
	"testing"
)

// jobManifest renders a one-container Job whose image line is line 6 and whose
// imagePullPolicy, when policy is not empty, is line 7. imageLine is the text
// of the image line after its ten columns of indentation.
func jobManifest(imageLine, policy string) string {
	m := "kind: Job\nspec:\n  template:\n    spec:\n      containers:\n          " + imageLine + "\n"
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
		{"digest image with IfNotPresent", jobManifest("image: "+digest, "IfNotPresent"), ""},
		{"digest image with no pull policy", jobManifest("image: "+digest, ""), ""},
		{"quoted values with trailing comments", jobManifest(`image: "`+digest+`" # pinned`, `"Always" # pull`), ""},
		{"tag image", jobManifest("image: "+tag, "IfNotPresent"), "line 6"},
		{"tag after a spaced dash", jobManifest("-  image: "+tag, ""), "line 6"},
		{"tag after a tab and dash", jobManifest("-\timage: "+tag, ""), "line 6"},
		{"tag in a flow mapping", jobManifest("{name: app, image: "+tag+"}", ""), "line 6"},
		{"tag in a JSON mapping", jobManifest(`{"image": "`+tag+`"}`, ""), "line 6"},
		{"imagePullPolicy Never", jobManifest("image: "+digest, "Never"), "line 7"},
		{"quoted imagePullPolicy Never", jobManifest("image: "+digest, `"Never"`), "line 7"},
		{"lowercase imagePullPolicy", jobManifest("image: "+digest, "ifnotpresent"), "line 7"},
		{"unknown imagePullPolicy", jobManifest("image: "+digest, "Sometimes"), "line 7"},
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
