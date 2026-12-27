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

// requiredEgressExcepts are the private, local and reserved IPv4 ranges the corpus egress policy excludes.
var requiredEgressExcepts = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "198.18.0.0/15"}

// missingEgressExcepts returns, in requiredEgressExcepts order, each required range that some NetworkPolicy
// 0.0.0.0/0 ipBlock does not except. Each block is judged alone, because Kubernetes joins the peers of all
// rules. Invalid YAML, or a manifest with no such block in a NetworkPolicy, is an error.
func missingEgressExcepts(manifest []byte) ([]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(manifest))
	saw := false
	lacking := map[string]bool{}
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
				for _, r := range requiredEgressExcepts {
					if !slices.Contains(peer.IPBlock.Except, r) {
						lacking[r] = true
					}
				}
			}
		}
	}
	if !saw {
		return nil, fmt.Errorf("corpus: manifest has no NetworkPolicy ipBlock with cidr 0.0.0.0/0")
	}
	var missing []string
	for _, r := range requiredEgressExcepts {
		if lacking[r] {
			missing = append(missing, r)
		}
	}
	return missing, nil
}

func egressPolicy(except ...string) string {
	return fmt.Sprintf("apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 0.0.0.0/0\n            except: [%s]\n", strings.Join(except, ", "))
}

func TestMissingEgressExcepts(t *testing.T) {
	t.Parallel()
	const uncoveredBlock = "        - ipBlock:\n            cidr: 0.0.0.0/0\n"
	const coveredBlock = "        - ipBlock:\n            cidr: 0.0.0.0/0\n            except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 100.64.0.0/10, 198.18.0.0/15]\n"
	tests := []struct {
		name, manifest string
		want           []string
		wantErr        bool
	}{
		{name: "lacks link-local", manifest: egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "198.18.0.0/15"), want: []string{"169.254.0.0/16"}},
		{name: "lacks carrier-grade NAT", manifest: egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "198.18.0.0/15"), want: []string{"100.64.0.0/10"}},
		{name: "lacks benchmark", manifest: egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10"), want: []string{"198.18.0.0/15"}},
		{name: "fully covered", manifest: egressPolicy("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "198.18.0.0/15")},
		{name: "covered block beside uncovered block", manifest: "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nspec:\n  egress:\n    - to:\n" + coveredBlock + uncoveredBlock, want: requiredEgressExcepts},
		{name: "no 0.0.0.0/0 block in NetworkPolicy", manifest: "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 10.0.0.0/8\n", wantErr: true},
		{name: "0.0.0.0/0 ipBlock outside NetworkPolicy", manifest: "apiVersion: v1\nkind: Pod\nspec:\n  egress:\n    - to:\n        - ipBlock:\n            cidr: 0.0.0.0/0\n", wantErr: true},
		{name: "invalid YAML", manifest: "egress: [\n", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := missingEgressExcepts([]byte(tc.manifest))
			if (err != nil) != tc.wantErr {
				t.Fatalf("missingEgressExcepts() error = %v, want error %t", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("missingEgressExcepts() = %v, want %v", got, tc.want)
			}
		})
	}
}
