package corpus

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// Materialize re-creates case c as a detached checkout at scratch/<c.ID>. The
// checkout is the Landed commit; for a seeded case the recorded mutation is
// applied on top and committed as a child commit, so `om review --base c.Base
// --head HEAD` sees the landing diff with the defect inside. The repo's own
// working tree is only touched through `git worktree add/remove/prune`.
// cleanup removes the checkout and is a no-op after its first call.
func Materialize(ctx context.Context, x execx.Exec, repo, scratch string, c Case) (checkout string, cleanup func() error, err error) {
	if err := checkMaterialize(repo, scratch, c); err != nil {
		return "", nil, err
	}
	abs, err := filepath.Abs(scratch)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(abs, c.ID)
	if _, err := os.Lstat(path); err == nil {
		return "", nil, fmt.Errorf("corpus: materialize %s: %s already exists", c.ID, path)
	} else if !os.IsNotExist(err) {
		return "", nil, err
	}
	if _, err := gitOut(ctx, x, repo, "worktree", "add", "--detach", path, c.Landed); err != nil {
		return "", nil, err
	}
	var once sync.Once
	var cleanErr error
	cleanup = func() error {
		once.Do(func() {
			// A cancelled caller context must not leave the worktree behind.
			bg := context.WithoutCancel(ctx)
			_, cleanErr = gitOut(bg, x, repo, "worktree", "remove", "--force", path)
			if _, err := gitOut(bg, x, repo, "worktree", "prune"); cleanErr == nil {
				cleanErr = err
			}
		})
		return cleanErr
	}
	if c.Kind == Seeded {
		if err := seed(ctx, x, path, c); err != nil {
			cleanup()
			return "", nil, err
		}
	}
	return path, cleanup, nil
}

func checkMaterialize(repo, scratch string, c Case) error {
	switch {
	case repo == "":
		return fmt.Errorf("corpus: materialize: repo is required")
	case scratch == "":
		return fmt.Errorf("corpus: materialize: scratch is required")
	case !results.SafeName(c.ID):
		return fmt.Errorf("corpus: materialize: unsafe case id %q", c.ID)
	case !sha40.MatchString(c.Base) || !sha40.MatchString(c.Landed):
		return fmt.Errorf("corpus: materialize %s: base and landed must be full 40-hex shas", c.ID)
	}
	switch c.Kind {
	case Unmodified:
	case Seeded:
		if c.Mutation == nil {
			return fmt.Errorf("corpus: materialize %s: seeded case has no mutation", c.ID)
		}
		if !filepath.IsLocal(c.Mutation.File) {
			return fmt.Errorf("corpus: materialize %s: mutation file %q is not a path inside the checkout", c.ID, c.Mutation.File)
		}
	default:
		return fmt.Errorf("corpus: materialize %s: unknown kind %q", c.ID, c.Kind)
	}
	return nil
}

// seed applies c's mutation in the checkout at path and commits it.
func seed(ctx context.Context, x execx.Exec, path string, c Case) error {
	mu := c.Mutation
	file := filepath.Join(path, filepath.FromSlash(mu.File))
	info, err := os.Stat(file)
	if err != nil {
		return fmt.Errorf("corpus: materialize %s: %w", c.ID, err)
	}
	src, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("corpus: materialize %s: %w", c.ID, err)
	}
	out, err := mutate.Apply(src, mu.Offset, mu.Orig, mu.New)
	if err != nil {
		return fmt.Errorf("corpus: materialize %s: %w", c.ID, err)
	}
	if err := os.WriteFile(file, out, info.Mode().Perm()); err != nil {
		return fmt.Errorf("corpus: materialize %s: %w", c.ID, err)
	}
	if _, err := gitOut(ctx, x, path, "-c", "user.name=eval", "-c", "user.email=eval@localhost", "commit", "-q", "-am", "eval: seeded defect"); err != nil {
		return fmt.Errorf("corpus: materialize %s: %w", c.ID, err)
	}
	return nil
}
