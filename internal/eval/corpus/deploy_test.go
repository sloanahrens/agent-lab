package corpus

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// TestShippedJobManifests runs CheckJobManifest on the corpus Job manifests the
// repo ships, so a tag image or a Never pull policy in them fails the gate, and
// checks base.yaml's egress excludes every required range. The files are read
// from the repo tree, relative to this package directory.
func TestShippedJobManifests(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"base.yaml", "job.yaml"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			manifest, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "corpus", name))
			if err != nil {
				t.Fatalf("read shipped manifest: %v", err)
			}
			if err := CheckJobManifest(manifest); err != nil {
				t.Fatalf("CheckJobManifest(deploy/corpus/%s) = %v, want nil", name, err)
			}
			if name == "base.yaml" {
				if missing, err := missingEgressExcepts(manifest); err != nil || len(missing) != 0 {
					t.Fatalf("missingEgressExcepts(base.yaml) = %v, %v; want nil, nil", missing, err)
				}
			}
		})
	}
}

// requiredEgressExcepts are the private and local IPv4 ranges the corpus egress policy excludes.
var requiredEgressExcepts = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "198.18.0.0/15"}

// missingEgressExcepts returns the required ranges missing from any NetworkPolicy 0.0.0.0/0 ipBlock; invalid YAML or none is an error.
func missingEgressExcepts(manifest []byte) ([]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(manifest))
	saw, absent := false, slices.Clone(requiredEgressExcepts)
	for {
		var doc struct {
			Kind string `yaml:"kind"`
			Spec struct {
				Egress []struct {
					To []struct {
						IPBlock *struct {
							CIDR   string   `yaml:"cidr"`
							Except []string `yaml:"except"`
						} `yaml:"ipBlock"`
					} `yaml:"to"`
				} `yaml:"egress"`
			} `yaml:"spec"`
		}
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("corpus: manifest is not valid YAML: %w", err)
		}
		if doc.Kind != "NetworkPolicy" {
			continue
		}
		for _, rule := range doc.Spec.Egress {
			for _, peer := range rule.To {
				if peer.IPBlock == nil || peer.IPBlock.CIDR != "0.0.0.0/0" {
					continue
				}
				saw = true
				absent = slices.DeleteFunc(absent, func(r string) bool { return slices.Contains(peer.IPBlock.Except, r) })
			}
		}
	}
	if !saw {
		return nil, fmt.Errorf("corpus: manifest has no NetworkPolicy ipBlock with cidr 0.0.0.0/0")
	}
	return absent, nil
}
func egressPolicy(except ...string) string {
	return fmt.Sprintf("apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 0.0.0.0/0\n            except: [%s]\n", strings.Join(except, ", "))
}

func TestMissingEgressExcepts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, manifest string
		want           []string
	}{
		{"lacks link-local", egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "198.18.0.0/15"), []string{"169.254.0.0/16"}},
		{"lacks carrier-grade NAT", egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "198.18.0.0/15"), []string{"100.64.0.0/10"}},
		{"no 0.0.0.0/0 block in NetworkPolicy", "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 10.0.0.0/8\n", nil},
		{"0.0.0.0/0 ipBlock outside NetworkPolicy", "apiVersion: v1\nkind: Pod\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 0.0.0.0/0\n", nil},
		{"invalid YAML", "egress: [\n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := missingEgressExcepts([]byte(tc.manifest))
			if (tc.want == nil) != (err != nil) || tc.want == nil && got != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("missingEgressExcepts() = %v, %v; want %v, nil error", got, err, tc.want)
			}
		})
	}
}
