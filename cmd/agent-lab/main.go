// Command agent-lab is the operator surface for the provider wrapper and the
// om-review eval. `ledger reconcile` is a monthly price sanity check: it
// compares the wrapper's ledger total with account-wide DeepSeek spend and
// fails when the ledger claims more than the account spent. It never edits
// the ledger. `eval om-review corpus|run|report` builds, runs and scores the
// reviewer comparison (see eval.go).
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
)

func main() { os.Exit(run(os.Args[1:], time.Now())) }

// run dispatches a subcommand and returns the process exit code: 0 on success,
// 1 when the ledger overcounts, 2 on any error.
func run(args []string, now time.Time) int {
	if len(args) > 0 && args[0] == "eval" {
		home, _ := os.UserHomeDir()
		var settings []debug.BuildSetting
		if info, ok := debug.ReadBuildInfo(); ok {
			settings = info.Settings
		}
		return runEval(args[1:], evalDeps{
			X: execx.OS{}, Now: time.Now, Stdout: os.Stdout, Stderr: os.Stderr,
			Getenv: os.Getenv, VerifyX: execx.OS{Drop: execx.Scrub}, Home: home, Commit: harnessCommit(settings),
		})
	}
	if len(args) < 2 || args[0] != "ledger" || args[1] != "reconcile" {
		fmt.Fprintln(os.Stderr, "usage: agent-lab ledger reconcile [--config PATH] [--observed-usd N]")
		fmt.Fprintln(os.Stderr, "       agent-lab eval om-review corpus|run|report|jobcheck [flags]")
		return 2
	}
	fs := flag.NewFlagSet("ledger reconcile", flag.ContinueOnError)
	cfgPath := fs.String("config", configPath(), "config file (default $AGENT_LAB_CONFIG or config/llm.json)")
	observed := fs.Float64("observed-usd", -1, "observed account-wide spend (default: ask deepseek-spend.py)")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-lab:", err)
		return 2
	}
	t, err := ledger.Open(cfg.StateDir(), time.Duration(cfg.LockWaitMs)*time.Millisecond).
		WithOrphanAfter(time.Duration(cfg.OrphanAfterSec) * time.Second).MonthTotal(now)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agent-lab:", err)
		return 2
	}

	obs := *observed
	if obs < 0 {
		if obs, err = observedSpend(now); err != nil {
			fmt.Fprintln(os.Stderr, "agent-lab:", err)
			return 2
		}
	}

	rep, ok := reconcile(t.USD, obs, reconcileTolerance)
	fmt.Println(rep)
	// Total.Open counts reserves still at worst case; Reclaimed counts those
	// released by a reclaim line after orphan_after_sec.
	fmt.Printf("open reserves %d   reclaimed %d   orphan_after_sec %d\n", t.Open, t.Reclaimed, cfg.OrphanAfterSec)
	if !ok {
		return 1
	}
	return 0
}
