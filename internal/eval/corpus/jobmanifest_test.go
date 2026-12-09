package corpus

import (
	"strings"
	"testing"
)

const (
	digest         = "registry.example.com/team/app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tag            = "registry.example.com/team/app:latest"
	containersHead = "kind: Job\nspec:\n  template:\n    spec:\n      containers:\n"
	initContainers = "kind: Job\nspec:\n  template:\n    spec:\n      initContainers:\n"
	containerItem  = "        - image: "
	policyPrefix   = "          imagePullPolicy: "
)

// jobManifest joins a Job head, whose container list starts on line 6, with the
// container lines given verbatim including their indentation.
func jobManifest(head string, lines ...string) string {
	return head + strings.Join(lines, "")
}

func TestCheckJobManifest(t *testing.T) {
	t.Parallel()
	rows := []struct{ name, manifest, want string }{
		{"digest image with IfNotPresent", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+"IfNotPresent\n"), ""},
		{"digest image with no pull policy", jobManifest(containersHead, containerItem+digest+"\n"), ""},
		{"digest image in initContainers", jobManifest(initContainers, containerItem+digest+"\n"), ""},
		{"quoted values with trailing comments", jobManifest(containersHead, containerItem+`"`+digest+`" # pinned`+"\n", policyPrefix+`"Always" # pull`+"\n"), ""},
		{"scalar item holding image text is not a key", jobManifest(containersHead, containerItem+digest+"\n", `        - "image: `+tag+`"`+"\n"), ""},

		{"tag image", jobManifest(containersHead, containerItem+tag+"\n"), "line 6:"},
		{"tag after a spaced dash", jobManifest(containersHead, "        -   image: "+tag+"\n"), "line 6:"},
		{"tag with a tab after the colon", jobManifest(containersHead, "        - image:\t"+tag+"\n"), "line 6:"},
		{"tag under a tab-indented key is invalid YAML", jobManifest(containersHead, "\t- image: "+tag+"\n"), "not valid YAML"},
		{"tag with a space before the colon", jobManifest(containersHead, "        - image : "+tag+"\n"), "line 6:"},
		{"policy with a space before the colon", jobManifest(containersHead, containerItem+digest+"\n", "          imagePullPolicy : Never\n"), "line 7:"},
		{"imagePullPolicy Never", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+"Never\n"), "line 7:"},
		{"quoted imagePullPolicy Never", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+`"Never"`+"\n"), "line 7:"},
		{"lowercase imagePullPolicy", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+"ifnotpresent\n"), "line 7:"},
		{"unknown imagePullPolicy", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+"Sometimes\n"), "line 7:"},
		{"mapping imagePullPolicy", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+"{name: Never}\n"), "line 7:"},
		{"tag in a flow mapping", jobManifest(containersHead, "        - {image: "+tag+", imagePullPolicy: Never}\n"), "line 6:"},
		{"tag in a JSON manifest", `{"kind":"Job","spec":{"containers":[{"image":"` + tag + `"}]}}`, "line 1:"},
		{"tag in an initContainers item", jobManifest(initContainers, containerItem+tag+"\n"), "line 6:"},
		{"tag image in an ephemeralContainers item", jobManifest("kind: Job\nspec:\n  template:\n    spec:\n      ephemeralContainers:\n", containerItem+tag+"\n"), "line 6:"},
		{"tag image in a CronJob jobTemplate", jobManifest("kind: CronJob\nspec:\n  jobTemplate:\n    spec:\n      template:\n        spec:\n          containers:\n", "            - image: "+tag+"\n"), "line 8:"},
		{"empty imagePullPolicy", jobManifest(containersHead, containerItem+digest+"\n", "          imagePullPolicy:\n"), "line 7:"},
		{"quoted empty imagePullPolicy", jobManifest(containersHead, containerItem+digest+"\n", policyPrefix+`""`+"\n"), "line 7:"},
		{"second of two container images is a tag", jobManifest(containersHead,
			"        - name: first\n          image: "+digest+"\n",
			"        - name: second\n          image: "+tag+"\n"), "line 9:"},
		{"container with no image", jobManifest(containersHead, "        - name: app\n"), "line 6:"},
		{"container list given as an alias", "kind: Job\nx: &list\n  - image: " + tag + "\nspec:\n  containers: *list\n", "line 2: YAML anchor &list"},
		{"container item given as an alias", "kind: Job\nx: &item\n  image: " + tag + "\nspec:\n  containers:\n    - *item\n", "line 2: YAML anchor &item"},
		{"merge key supplies the pull policy", "kind: Job\nspec:\n  containers:\n    - <<: {imagePullPolicy: Never}\n      image: " + digest + "\n", "line 4: YAML merge key"},
		{"alias to an anchor defined in an earlier document", "kind: Job\nspec:\n  containers:\n    - image: " + digest + "\n---\nkind: Job\nspec:\n  containers:\n    - image: *img\n", "not valid YAML"},
		{"manifest with no container", "kind: Job\nmetadata:\n  name: review\n", "has no container image line"},
		{"not valid YAML", "kind: Job\nspec: [\n", "not valid YAML"},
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
