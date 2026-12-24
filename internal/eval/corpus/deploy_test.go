package corpus

import (
	"os"
	"path/filepath"
	"testing"
)

// TestShippedJobManifests runs CheckJobManifest on the corpus Job manifests the
// repo ships, so a tag image or a Never pull policy in them fails the gate. The
// files are read from the repo tree, relative to this package directory.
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
		})
	}
}
