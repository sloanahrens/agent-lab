// Package stack builds the provider wrapper's one fixed decorator order.
// Callers never assemble layers themselves.
package stack

import (
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/layers"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
)

// New builds the fixed layer order, outermost first:
// Retrying -> Tiered -> Approved -> Capped -> base. bases maps provider
// config names to Providers: SDK providers in production, replay in the gate.
// Callers never assemble layers themselves.
func New(cfg config.Config, bases map[string]llm.Provider) llm.Provider {
	reg := llm.NewRegistry()
	for name, p := range bases {
		reg.Register(name, p)
	}
	var p llm.Provider = reg
	p = layers.Capped{
		Next: p,
		L: ledger.Open(cfg.StateDir(), time.Duration(cfg.LockWaitMs)*time.Millisecond).
			WithOrphanAfter(time.Duration(cfg.OrphanAfterSec) * time.Second),
		CapUSD: cfg.CapUSD,
		Prices: cfg.Prices,
	}
	p = layers.Approved{Next: p, Cfg: cfg}
	p = layers.Tiered{Next: p, Cfg: cfg}
	return layers.Retrying{
		Next:        p,
		MaxRetries:  cfg.MaxRetries,
		Base:        500 * time.Millisecond,
		MaxDelay:    8 * time.Second,
		CallTimeout: time.Duration(cfg.CallTimeoutSec) * time.Second,
	}
}
