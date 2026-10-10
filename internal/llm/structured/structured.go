package structured

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

type Options struct {
	Schema     string // optional JSON Schema text, appended to the system prompt as guidance only
	MaxRepairs int    // 0 = default 2; -1 = none
	SaveDir    string // where unparseable output is saved; "" = os.TempDir()
}

// Complete calls p, then runs parse on the text. On a parse failure it feeds
// the model's output and the exact validation error back and tries again, up
// to MaxRepairs times. Errors from the provider (cap, approval, tag,
// transport) end the loop at once. Failing closed: it never returns a value
// with a nil error unless parse succeeded.
func Complete[T any](ctx context.Context, p llm.Provider, req llm.Request,
	parse func(text string) (T, error), opts Options) (T, llm.Response, error) {

	var zero T
	repairs := opts.MaxRepairs
	switch {
	case repairs == 0:
		repairs = 2
	case repairs < 0:
		repairs = 0
	}
	if opts.Schema != "" {
		req.System += "\n\nRespond with a single JSON object matching this JSON Schema:\n" + opts.Schema
	}
	base := append([]llm.Message(nil), req.Messages...)
	var total llm.Response
	var lastText string
	var lastErr error
	for attempt := 0; attempt <= repairs; attempt++ {
		resp, err := p.Complete(ctx, req)
		if err != nil {
			return zero, total, err
		}
		total.InTokens += resp.InTokens
		total.OutTokens += resp.OutTokens
		total.CostUSD += resp.CostUSD
		total.Model, total.Text = resp.Model, resp.Text
		total.Attempts++
		v, perr := parse(resp.Text)
		if perr == nil {
			return v, total, nil
		}
		lastText, lastErr = resp.Text, perr
		req.Messages = append(append([]llm.Message(nil), base...),
			llm.Message{Role: "assistant", Text: resp.Text},
			llm.Message{Role: "user", Text: fmt.Sprintf("Your reply failed validation: %v\nReturn only the corrected JSON object.", perr)},
		)
	}
	path := save(opts.SaveDir, req.Tag, lastText, lastErr)
	return zero, total, fmt.Errorf("%w: %v (output saved to %s)", llm.ErrUnparseable, lastErr, path)
}

func save(dir, tag, text string, perr error) string {
	if dir == "" {
		dir = os.TempDir()
	}
	path := filepath.Join(dir, fmt.Sprintf("unparseable-%s-%s.txt", time.Now().UTC().Format("20060102T150405.000000000"), tag))
	body := fmt.Sprintf("parse error: %v\n\n%s\n", perr, text)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Sprintf("(could not save: %v)", errors.Unwrap(err))
	}
	return path
}
