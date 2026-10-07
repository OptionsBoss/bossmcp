package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zalando/go-keyring"

	"github.com/trumae/goboss/bossmcp/internal/notify"
	"github.com/trumae/goboss/bossmcp/internal/secrets"
)

// fakeNotifier plays the human: answer is what the "click" is, or
// nothing (wait for the context) when it's empty.
type fakeNotifier struct {
	actions bool
	answer  notify.Result
	wait    bool
	err     error
	asked   []notify.Request
}

func (f *fakeNotifier) SupportsActions() bool { return f.actions }
func (f *fakeNotifier) Close() error          { return nil }
func (f *fakeNotifier) Notify(ctx context.Context, req notify.Request) (notify.Result, error) {
	f.asked = append(f.asked, req)
	if f.err != nil {
		return notify.Result{}, f.err
	}
	if f.wait {
		<-ctx.Done()
		return notify.Result{Outcome: notify.Expired}, nil
	}
	return f.answer, nil
}

var (
	approve = notify.Result{Outcome: notify.ActionInvoked, Action: "approve"}
	deny    = notify.Result{Outcome: notify.ActionInvoked, Action: "deny"}
)

const (
	keySentinel    = "KEY-sentinel-a1b2"
	secretSentinel = "SECRET-sentinel-c3d4"
)

type accountFixture struct {
	cs       *sdk.ClientSession
	accounts *secrets.Store
	auditLog string
}

func newAccountFixture(t *testing.T, consent *Consent) accountFixture {
	t.Helper()
	return newFixture(t, consent, nil)
}

func newFixture(t *testing.T, consent *Consent, trading *Trading) accountFixture {
	t.Helper()
	return newFixtureWith(t, consent, trading, nil)
}

func newFixtureWith(t *testing.T, consent *Consent, trading *Trading, pause *Pause) accountFixture {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	st, err := secrets.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cred := secrets.Credential{APIKey: keySentinel, Secret: secretSentinel}
	for _, a := range []secrets.Account{
		{Venue: "deribit", Name: "main", Network: secrets.Testnet},
		{Venue: "deribit", Name: "hedge", Network: secrets.Mainnet},
		{Venue: "bybit", Name: "b1", Network: secrets.Testnet},
	} {
		if err := st.Add(a, cred); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(dir, "audit.log")
	audit, err := OpenAudit(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { audit.Close() })
	cs := connectWith(t, Config{Version: "test", Lang: "en", Site: newSite(t, nil), Accounts: st, Consent: consent, Trading: trading, Audit: audit, Pause: pause})
	return accountFixture{cs: cs, accounts: st, auditLog: logPath}
}

func (f accountFixture) entries(t *testing.T) []AuditEntry {
	t.Helper()
	fh, err := os.Open(f.auditLog)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var out []AuditEntry
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		var e AuditEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("audit line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

// D1: the AI sees only each venue's default, never other accounts, never
// a credential.
func TestListAccountsShowsOnlyDefaults(t *testing.T) {
	f := newAccountFixture(t, &Consent{})
	res, err := f.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "account_list_accounts"})
	if err != nil || res.IsError {
		t.Fatalf("%v %v", err, toolText(res))
	}
	raw := toolText(res)
	if strings.Contains(raw, "hedge") || strings.Contains(raw, "sentinel") {
		t.Fatalf("list leaked a non-default account or a credential: %s", raw)
	}
	var out listAccountsOut
	json.Unmarshal([]byte(raw), &out)
	if len(out.Accounts) != 2 || out.Accounts[0] != (accountOut{"deribit", "main", "testnet"}) ||
		out.Accounts[1] != (accountOut{"bybit", "b1", "testnet"}) {
		t.Fatalf("accounts = %+v", out.Accounts)
	}
}

func TestSetDefaultApproved(t *testing.T) {
	n := &fakeNotifier{actions: true, answer: approve}
	f := newAccountFixture(t, &Consent{Notifier: n})
	var out setDefaultOut
	call(t, f.cs, "account_set_default", map[string]any{"venue": "deribit", "account_name": "hedge"}, &out)
	if !out.Changed || !f.accounts.IsDefault("deribit", "hedge") {
		t.Fatalf("approved change not applied: %+v", out)
	}
	if len(n.asked) != 1 || !strings.Contains(n.asked[0].Body, "MAINNET") || !n.asked[0].Critical {
		t.Fatalf("prompt = %+v; a mainnet switch must say so, on a critical notification", n.asked)
	}
	e := f.entries(t)
	last := e[len(e)-1]
	if last.Action != "account_set_default" || last.Decision != DecisionApproved || last.ConsentID == "" {
		t.Fatalf("audit entry = %+v", last)
	}
}

func TestSetDefaultNotApprovedChangesNothing(t *testing.T) {
	cases := []struct {
		name    string
		consent *Consent
		code    ErrorCode
		dec     Decision
	}{
		{"rejected", &Consent{Notifier: &fakeNotifier{actions: true, answer: deny}}, CodeConsentDenied, DecisionDenied},
		{"dismissed", &Consent{Notifier: &fakeNotifier{actions: true, answer: notify.Result{Outcome: notify.Dismissed}}}, CodeConsentDenied, DecisionDenied},
		{"timeout", &Consent{Notifier: &fakeNotifier{actions: true, wait: true}, Timeout: 50 * time.Millisecond}, CodeConsentTimeout, DecisionTimeout},
		{"no way to ask", &Consent{}, CodeConsentUnavailable, DecisionUnavailable},
		{"no buttons, no window", &Consent{Notifier: &fakeNotifier{actions: false, answer: approve}}, CodeConsentUnavailable, DecisionUnavailable},
		{"window rejected", &Consent{Window: func(context.Context, string, string) (bool, error) { return false, nil }}, CodeConsentDenied, DecisionDenied},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newAccountFixture(t, c.consent)
			if code := callErr(t, f.cs, "account_set_default", map[string]any{"venue": "deribit", "account_name": "hedge"}); code != c.code {
				t.Fatalf("code %q, want %q", code, c.code)
			}
			if !f.accounts.IsDefault("deribit", "main") {
				t.Fatal("default changed without approval")
			}
			e := f.entries(t)
			if last := e[len(e)-1]; last.Decision != c.dec || last.Reason != string(c.code) {
				t.Fatalf("audit = %+v", last)
			}
		})
	}
}

// Notification server without buttons: the consent window is the fallback.
func TestSetDefaultFallsBackToWindow(t *testing.T) {
	var shown string
	window := func(_ context.Context, title, body string) (bool, error) { shown = body; return true, nil }
	for _, n := range []notify.Notifier{
		&fakeNotifier{actions: false},
		&fakeNotifier{actions: true, err: errors.New("server vanished")},
	} {
		f := newAccountFixture(t, &Consent{Notifier: n, Window: window})
		var out setDefaultOut
		call(t, f.cs, "account_set_default", map[string]any{"venue": "deribit", "account_name": "hedge"}, &out)
		if !out.Changed || !strings.Contains(shown, "hedge") {
			t.Fatalf("window fallback: %+v, body %q", out, shown)
		}
	}
}

func TestSetDefaultNoopAndErrorsDontAsk(t *testing.T) {
	n := &fakeNotifier{actions: true, answer: approve}
	f := newAccountFixture(t, &Consent{Notifier: n})
	var out setDefaultOut
	call(t, f.cs, "account_set_default", map[string]any{"venue": "deribit", "account_name": "main"}, &out)
	if out.Changed {
		t.Fatal("already-default reported as changed")
	}
	if code := callErr(t, f.cs, "account_set_default", map[string]any{"venue": "deribit", "account_name": "nope"}); code != CodeNotFound {
		t.Fatalf("unknown account: %q", code)
	}
	if code := callErr(t, f.cs, "account_set_default", map[string]any{"venue": "binance", "account_name": "main"}); code != CodeInvalidArgument {
		t.Fatalf("unknown venue: %q", code)
	}
	if len(n.asked) != 0 {
		t.Fatalf("asked the user %d times for actions that change nothing", len(n.asked))
	}
}

// PROMPT.md §9: the audit log never contains a credential. Every call is
// logged (read-only ones with decision n/a), and nothing in the file
// matches the credential sentinels.
func TestAuditLogsEveryCallAndNoCredential(t *testing.T) {
	f := newAccountFixture(t, &Consent{Notifier: &fakeNotifier{actions: true, answer: approve}})
	ctx := context.Background()
	f.cs.CallTool(ctx, &sdk.CallToolParams{Name: "trumae_get_strategy", Arguments: map[string]any{"slug": "long-call"}})
	f.cs.CallTool(ctx, &sdk.CallToolParams{Name: "account_list_accounts"})
	f.cs.CallTool(ctx, &sdk.CallToolParams{Name: "account_set_default", Arguments: map[string]any{"venue": "deribit", "account_name": "hedge"}})
	e := f.entries(t)
	if len(e) != 3 || e[0].Decision != DecisionNA || e[1].Decision != DecisionNA || e[2].Decision != DecisionApproved {
		t.Fatalf("audit entries = %+v", e)
	}
	if string(e[0].Params) != `{"slug":"long-call"}` {
		t.Fatalf("params = %s", e[0].Params)
	}
	b, _ := os.ReadFile(f.auditLog)
	if strings.Contains(string(b), "sentinel") {
		t.Fatalf("audit log contains a credential:\n%s", b)
	}
	if fi, _ := os.Stat(f.auditLog); fi.Mode().Perm() != 0o600 {
		t.Fatalf("audit.log mode %v", fi.Mode().Perm())
	}
}

// The audit log records tool inputs verbatim, which is only safe while no
// tool accepts a credential. A future tool that grows an api_key/secret
// parameter fails here instead of quietly writing it to disk.
func TestNoToolTakesACredential(t *testing.T) {
	f := newAccountFixture(t, &Consent{})
	res, err := f.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := regexp.MustCompile(`(?i)secret|passphrase|password|api_?key|token`)
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		var schema struct {
			Properties map[string]any `json:"properties"`
		}
		json.Unmarshal(b, &schema)
		for name := range schema.Properties {
			if bad.MatchString(name) {
				t.Errorf("%s takes %q as input", tool.Name, name)
			}
		}
	}
}

// slowNotifier answers after a delay and records how many prompts were on
// screen at once.
type slowNotifier struct {
	mu        sync.Mutex
	open, max int
}

func (s *slowNotifier) SupportsActions() bool { return true }
func (s *slowNotifier) Close() error          { return nil }
func (s *slowNotifier) Notify(ctx context.Context, _ notify.Request) (notify.Result, error) {
	s.mu.Lock()
	s.open++
	s.max = max(s.max, s.open)
	s.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	s.mu.Lock()
	s.open--
	s.mu.Unlock()
	return approve, nil
}

// D2 / phase 5: concurrent requests queue -- one prompt on screen at a
// time, each answered on its own.
func TestConsentPromptsOneAtATime(t *testing.T) {
	n := &slowNotifier{}
	c := &Consent{Notifier: n}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d, _ := c.Ask(context.Background(), Prompt{Title: "x"}); d != DecisionApproved {
				t.Errorf("decision %q", d)
			}
		}()
	}
	wg.Wait()
	if n.max != 1 {
		t.Fatalf("%d prompts on screen at once", n.max)
	}
	// A caller that gives up while queued gets a no.
	c.turn <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if d, _ := c.Ask(ctx, Prompt{}); d != DecisionTimeout {
		t.Fatalf("queued and abandoned: %q", d)
	}
	<-c.turn
}
