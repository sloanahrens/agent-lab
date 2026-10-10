package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// reconcileTolerance is the default allowance for the wrapper ledger exceeding
// account-wide spend. Pricing drift inside 10% is not worth failing over;
// anything beyond it means an overcounted or wrongly priced ledger entry.
const reconcileTolerance = 0.10

// spendScript reports account-wide DeepSeek spend for the last 31 days. It is
// the fallback when --observed-usd is omitted, and it is never run in tests.
var spendScript = filepath.Join(os.Getenv("HOME"), ".claude", "tools", "deepseek-spend.py")

// reconcile compares the wrapper ledger's month total with observed
// account-wide DeepSeek spend. The ledger is a subset of observed spend, so
// only an overcount (ledger > observed*(1+tol)) fails.
func reconcile(ledgerUSD, observedUSD, tol float64) (string, bool) {
	rep := fmt.Sprintf("ledger $%.4f   observed (account-wide) $%.4f   untagged $%.4f",
		ledgerUSD, observedUSD, observedUSD-ledgerUSD)
	if ledgerUSD > observedUSD*(1+tol) {
		return rep + "\nFAIL: ledger exceeds observed spend beyond tolerance (check the price table)", false
	}
	return rep, true
}

// configPath is the config file to load: $AGENT_LAB_CONFIG when set, else the
// repo's config/llm.json relative to the working directory.
func configPath() string {
	if p := os.Getenv("AGENT_LAB_CONFIG"); p != "" {
		return p
	}
	return "config/llm.json"
}

// observedSpend runs spendScript and sums the per-day spend entries that fall
// in now's UTC month, the same month the wrapper ledger covers. Any failure to
// run or parse the script fails closed rather than reporting zero spend, which
// would read as an overcounted ledger.
func observedSpend(now time.Time) (float64, error) {
	out, err := exec.Command("python3", spendScript, "--json", "--days", "31").Output()
	if err != nil {
		return 0, fmt.Errorf("%s: %w", spendScript, err)
	}
	var rep struct {
		PerDay map[string]struct {
			Spent float64 `json:"spent"`
		} `json:"per_day"`
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		return 0, fmt.Errorf("%s: unparseable output: %w", spendScript, err)
	}
	if rep.PerDay == nil { // a schema change must not read as zero spend
		return 0, fmt.Errorf("%s: output has no per_day", spendScript)
	}
	month := now.UTC().Format("2006-01")
	var total float64
	for day, d := range rep.PerDay {
		if strings.HasPrefix(day, month) {
			total += d.Spent
		}
	}
	return total, nil
}
