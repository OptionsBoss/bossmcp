package mcp

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/site"
)

// The BOSS pass (the site's /api/v2): site tools send it with every
// call (internal/site), and placing orders requires a Pro + MCP one.
// These are the site's own codes, passed through to the agent.
const (
	CodePassRequired  = ErrorCode(api.CodePassRequired)
	CodePassExpired   = ErrorCode(api.CodePassExpired)
	CodePassInvalid   = ErrorCode(api.CodePassInvalid)
	CodePlanRequired  = ErrorCode(api.CodePlanRequired)
	CodeQuotaExceeded = ErrorCode(api.CodeQuotaExceeded)
)

// whereToGetOne ends every pass error: what the user does about it.
func whereToGetOne(checkout string) string {
	s := " The user adds a pass from the BOSSMCP tray icon (BOSS pass…) or with `bossmcp pass set`."
	if checkout != "" {
		s = " The user can get one at " + checkout + "." + s
	}
	return s
}

// apiErrorMessage is a site error's message with what the agent needs to
// tell the user: when a used-up quota starts over, and where a pass is
// sold.
func apiErrorMessage(ce *api.Error) string {
	msg := ce.Message
	if ce.ResetAt != nil {
		msg += fmt.Sprintf(" (resets at %s)", ce.ResetAt.UTC().Format(time.RFC3339))
	}
	switch ce.Code {
	case api.CodePassRequired, api.CodePassExpired, api.CodePassInvalid, api.CodePlanRequired:
		msg += whereToGetOne(ce.Checkout)
	case api.CodeQuotaExceeded:
		msg += " A BOSS Pro + MCP pass raises the limit." + whereToGetOne(ce.Checkout)
	}
	return msg
}

// Membership is the order tools' pass check: a valid Pro + MCP pass, as
// the site itself judges it (/api/v2/pass). A yes is remembered for a
// while, so a burst of orders doesn't ask each time; a no never is, so a
// pass added a second ago works on the next call.
//
// This runs on the user's machine, so whoever builds BOSSMCP from source
// can take it out; what they can't take out is the site's own check on
// the scanner and paper analysis. The plan accepts that trade.
type Membership struct {
	Site *site.Client
	TTL  time.Duration // how long a yes is remembered; 0 = 10 minutes
	Now  func() time.Time

	mu      sync.Mutex
	okUntil time.Time
}

func (m *Membership) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Check returns nil when orders may go out, or the tool error to return.
func (m *Membership) Check(ctx context.Context) error {
	m.mu.Lock()
	ok := m.now().Before(m.okUntil)
	m.mu.Unlock()
	if ok {
		return nil
	}
	st, err := m.Site.PassStatus(ctx, "")
	if errors.Is(err, site.ErrNoV2) {
		// A site older than passes has no subscription to check.
		return nil
	}
	var ce *api.Error
	if errors.As(err, &ce) {
		if ce.Code == api.CodePassRequired {
			ce.Message = "placing orders through BOSSMCP needs a BOSS Pro + MCP pass, and none is set"
		}
		return &Error{Code: ErrorCode(ce.Code), Message: apiErrorMessage(ce)}
	}
	if err != nil {
		return siteErr(err)
	}
	if st.Plan != api.PlanProMCP {
		return &Error{Code: CodePlanRequired, Message: "placing orders through BOSSMCP needs the Pro + MCP plan; this pass is " + st.Plan + "." + whereToGetOne(m.Site.Checkout(ctx))}
	}
	ttl := m.TTL
	if ttl == 0 {
		ttl = 10 * time.Minute
	}
	m.mu.Lock()
	m.okUntil = m.now().Add(ttl)
	m.mu.Unlock()
	return nil
}
