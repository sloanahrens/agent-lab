package llm

import (
	"errors"
	"fmt"
)

var (
	ErrCapExceeded    = errors.New("llm: monthly cap exceeded")
	ErrNotApproved    = errors.New("llm: tag not approved for this tier")
	ErrUnknownTag     = errors.New("llm: unknown capability tag")
	ErrUnknownModel   = errors.New("llm: model has no price entry")
	ErrInvalidRequest = errors.New("llm: invalid request or cost")
	ErrLedgerBusy     = errors.New("llm: ledger lock busy")
	ErrLedgerCorrupt  = errors.New("llm: ledger has an unparseable line")
	ErrNoFixture      = errors.New("llm: no recorded fixture for request")
	ErrUnparseable    = errors.New("llm: model output failed validation")
	ErrTruncated      = errors.New("llm: reply stopped at max_tokens before any text")
	ErrNoKey          = errors.New("llm: api key unavailable")
)

// TransportError is a failed API call. Status 0 means no HTTP response
// (network error, per-call timeout).
type TransportError struct {
	Status int
	Err    error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("llm transport (status %d): %v", e.Status, e.Err)
}

func (e *TransportError) Unwrap() error { return e.Err }

// Retryable reports whether the Retrying layer may try again.
func (e *TransportError) Retryable() bool {
	return e.Status == 0 || e.Status == 429 || e.Status >= 500
}
