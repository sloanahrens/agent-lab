// Command agent-lab is the operator surface for the om-review eval.
// `eval om-review corpus|run|report|jobcheck` builds and runs the reviewer
// comparison and prints its report (see eval.go).
package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
)

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

// run dispatches a subcommand and returns the process exit code: 0 on success,
// 2 on any error.
func run(args []string, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "eval" {
		home, _ := os.UserHomeDir()
		var settings []debug.BuildSetting
		if info, ok := debug.ReadBuildInfo(); ok {
			settings = info.Settings
		}
		return runEval(args[1:], evalDeps{
			X: execx.OS{}, Now: time.Now, Stdout: os.Stdout, Stderr: stderr,
			Getenv: os.Getenv, VerifyX: execx.OS{Drop: execx.Scrub}, Home: home, Commit: harnessCommit(settings),
		})
	}
	fmt.Fprintln(stderr, evalUsage)
	return 2
}
