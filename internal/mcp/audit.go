package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Audit is BOSSMCP's append-only record of every tool call (PROMPT.md
// §5.3 step 7, D1): one JSON object per line in <config-dir>/audit.log,
// 0600. Read-only tools are logged too, with decision "n/a", so the log
// answers "what did the AI look at before it asked to do X".
//
// It is the human's, not the AI's: there is no tool or resource that
// reads it back (PROMPT.md Q4).
type Audit struct {
	mu  sync.Mutex
	f   *os.File
	now func() time.Time
}

// AuditEntry is one line of audit.log.
type AuditEntry struct {
	TS     time.Time       `json:"ts"`
	Action string          `json:"action"`
	Params json.RawMessage `json:"params"`
	// Decision is the consent answer, or "n/a" for a tool that needs none.
	Decision  Decision `json:"decision"`
	Reason    string   `json:"reason,omitempty"`
	ConsentID string   `json:"consent_id,omitempty"`
	LatencyMS int64    `json:"latency_ms"`
}

// OpenAudit opens path for appending, creating it 0600.
func OpenAudit(path string) (*Audit, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	// O_CREATE's mode only applies to a new file.
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, err
	}
	return &Audit{f: f, now: time.Now}, nil
}

func (a *Audit) Close() error { return a.f.Close() }

// maxAuditParams bounds what one call leaves in the log: the input is the
// AI's to write, and no real call comes near it.
const maxAuditParams = 64 << 10

func (a *Audit) log(e AuditEntry) error {
	if len(e.Params) > maxAuditParams {
		// Still JSON, and still the call's venue, which the history filters by.
		var p struct {
			Venue string `json:"venue,omitempty"`
		}
		json.Unmarshal(e.Params, &p)
		if len(p.Venue) > 32 {
			p.Venue = ""
		}
		e.Params, _ = json.Marshal(map[string]any{"venue": p.Venue, "omitted_bytes": len(e.Params)})
	}
	if len(e.Reason) > maxAuditParams {
		e.Reason = strings.ToValidUTF8(e.Reason[:maxAuditParams], "")
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// One write per line: with O_APPEND the line lands whole.
	_, err = a.f.Write(append(b, '\n'))
	return err
}

// auditRecord is how a handler tells the audit wrapper about consent;
// it rides in the context the wrapper hands the handler.
type auditRecord struct {
	decision  Decision
	consentID string
}

type auditKey struct{}

// recordConsent notes a consent outcome for the current call's audit entry.
func recordConsent(ctx context.Context, d Decision, id string) {
	if r, ok := ctx.Value(auditKey{}).(*auditRecord); ok {
		r.decision, r.consentID = d, id
	}
}

// toolEnv is what every tool call passes through before its handler:
// the pause switch, then the audit log -- and, on the way out, the
// disclaimer every successful result carries.
type toolEnv struct {
	audit      *Audit
	pause      *Pause
	disclaimer string
}

// addTool registers a tool through toolEnv. Every BOSSMCP tool goes
// through here -- registering one with sdk.AddTool directly would skip
// both the pause switch and the log.
//
// Params is the tool's own typed input, marshaled back to JSON. That is
// only safe because no tool takes a credential as input -- credentials go
// in through the accounts wizard, never through MCP -- and
// TestNoToolTakesACredential holds that.
func addTool[In, Out any](s *sdk.Server, env *toolEnv, t *sdk.Tool, h sdk.ToolHandlerFor[In, Out]) {
	if env == nil {
		env = &toolEnv{}
	}
	sdk.AddTool(s, t, func(ctx context.Context, req *sdk.CallToolRequest, in In) (*sdk.CallToolResult, Out, error) {
		rec := &auditRecord{decision: DecisionNA}
		start := time.Now()
		var (
			res *sdk.CallToolResult
			out Out
			err error
		)
		if until, paused := env.pause.Until(); paused {
			err = pausedError(until)
		} else {
			res, out, err = h(context.WithValue(ctx, auditKey{}, rec), req, in)
		}
		if err == nil && env.disclaimer != "" {
			res = withDisclaimer(res, out, env.disclaimer)
		}
		if env.audit == nil {
			return res, out, err
		}
		params, _ := json.Marshal(in)
		e := AuditEntry{
			TS: start.UTC(), Action: t.Name, Params: params,
			Decision: rec.decision, ConsentID: rec.consentID,
			LatencyMS: time.Since(start).Milliseconds(),
		}
		var te *Error
		if errors.As(err, &te) {
			e.Reason = string(te.Code)
		} else if err != nil {
			e.Reason = err.Error()
		}
		if lerr := env.audit.log(e); lerr != nil {
			slog.Error("writing audit log", "err", lerr)
		}
		return res, out, err
	})
}

// withDisclaimer appends the disclaimer as the result's last text, after
// the JSON of out -- the SDK only writes that JSON itself when Content is
// empty, and still fills StructuredContent from out either way.
func withDisclaimer[Out any](res *sdk.CallToolResult, out Out, disclaimer string) *sdk.CallToolResult {
	if res == nil {
		res = &sdk.CallToolResult{}
	}
	if res.Content == nil {
		b, err := json.Marshal(out)
		if err != nil {
			return res
		}
		res.Content = []sdk.Content{&sdk.TextContent{Text: string(b)}}
	}
	res.Content = append(res.Content, &sdk.TextContent{Text: disclaimer})
	return res
}
