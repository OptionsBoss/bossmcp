package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/notify"
	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

// fakeClient stands in for an authenticated venue and records every
// state-changing call, so tests can prove nothing reaches the venue
// without approval.
type fakeClient struct {
	mu        sync.Mutex
	placed    []venue.OrderRequest
	cancelled []string
	amended   []venue.AmendRequest
	current   venue.Order
	err       error
	// during, when set, runs while PlaceOrder is on its way to the venue.
	during func(ctx context.Context)
	// failOn makes PlaceOrder reject these instruments.
	failOn map[string]error
}

func (f *fakeClient) PlaceOrder(ctx context.Context, r venue.OrderRequest) (venue.Order, error) {
	if f.during != nil {
		f.during(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return venue.Order{}, f.err
	}
	if err := f.failOn[r.Instrument]; err != nil {
		return venue.Order{}, err
	}
	f.placed = append(f.placed, r)
	return venue.Order{ID: "1", Instrument: r.Instrument, Side: string(r.Side), State: "open", Price: r.Price, Amount: r.Amount, Label: r.Label}, nil
}
func (f *fakeClient) CancelOrder(_ context.Context, id string) (venue.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	o := f.current
	o.State = "cancelled"
	return o, nil
}
func (f *fakeClient) AmendOrder(_ context.Context, r venue.AmendRequest) (venue.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.amended = append(f.amended, r)
	return f.current, nil
}
func (f *fakeClient) GetOrder(_ context.Context, id string) (venue.Order, error) {
	if id != f.current.ID {
		return venue.Order{}, &venue.Error{Venue: "deribit", Code: "10004", Message: "order_not_found"}
	}
	return f.current, nil
}
func (f *fakeClient) OpenOrders(context.Context) ([]venue.Order, error) {
	return []venue.Order{f.current}, nil
}
func (f *fakeClient) Positions(context.Context) ([]venue.Position, error) {
	return []venue.Position{{Instrument: inst, Size: 0.5}}, nil
}
func (f *fakeClient) Balances(context.Context) ([]venue.Balance, error) {
	return []venue.Balance{{Currency: "BTC", Equity: 10}}, nil
}
func (f *fakeClient) PriceUnit(string) string { return "BTC" }

const inst = "BTC-27JUN25-100000-C"

type tradingFixture struct {
	accountFixture
	client   *fakeClient
	notifier *fakeNotifier
	trading  *Trading
	builds   int
}

func newTradingFixture(t *testing.T, answer notify.Result, window ...WindowPrompt) *tradingFixture {
	t.Helper()
	tf := &tradingFixture{
		client:   &fakeClient{current: venue.Order{ID: "77", Instrument: inst, Side: "buy", State: "open", Price: 0.0125, Amount: 0.5}},
		notifier: &fakeNotifier{actions: true, answer: answer},
	}
	tf.trading = &Trading{NewClient: func(v string, n secrets.Network, c secrets.Credential) (venue.Client, error) {
		tf.builds++
		if c.APIKey != keySentinel {
			t.Errorf("client built without the keychain credential")
		}
		if v != "deribit" {
			return nil, venue.ErrUnsupported
		}
		return tf.client, nil
	}}
	consent := &Consent{Notifier: tf.notifier, Lang: "pt"}
	if len(window) > 0 {
		consent.Window = window[0]
	}
	tf.accountFixture = newFixture(t, consent, tf.trading)
	return tf
}

var buyArgs = map[string]any{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0.5, "price": 0.0125}

func TestPlaceOrderApproved(t *testing.T) {
	f := newTradingFixture(t, approve)
	var out orderOut
	call(t, f.cs, "venue_place_order", buyArgs, &out)
	if len(f.client.placed) != 1 {
		t.Fatalf("placed %d orders", len(f.client.placed))
	}
	r := f.client.placed[0]
	if r.Instrument != inst || r.Side != venue.Buy || r.Amount != 0.5 || r.Price != 0.0125 || r.PostOnly {
		t.Fatalf("sent %+v", r)
	}
	e := f.entries(t)
	last := e[len(e)-1]
	if last.Decision != DecisionApproved || r.Label != "bossmcp"+last.ConsentID {
		t.Fatalf("label %q not tied to audit consent id %q", r.Label, last.ConsentID)
	}
	if out.Account.AccountName != "main" || out.Preview == nil || out.Preview.Market != nil {
		t.Fatalf("out = %+v (testnet order must carry a preview without market data)", out)
	}
	asked := f.notifier.asked[0]
	if !strings.Contains(asked.Title, "COMPRA") || !strings.Contains(asked.Body, "0.0125 BTC") ||
		!strings.Contains(asked.Body, "testnet") || !hasAction(asked, "details") {
		t.Fatalf("prompt = %+v", asked)
	}
}

func hasAction(r notify.Request, key string) bool {
	for _, a := range r.Actions {
		if a.Key == key {
			return true
		}
	}
	return false
}

func TestPlaceOrderNotApprovedSendsNothing(t *testing.T) {
	for _, answer := range []notify.Result{deny, {Outcome: notify.Dismissed}} {
		f := newTradingFixture(t, answer)
		if code := callErr(t, f.cs, "venue_place_order", buyArgs); code != CodeConsentDenied {
			t.Fatalf("code %q", code)
		}
		if len(f.client.placed) != 0 {
			t.Fatal("order sent without approval")
		}
	}
}

func TestPlaceOrderValidationAsksNobody(t *testing.T) {
	f := newTradingFixture(t, approve)
	bad := []map[string]any{
		{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0.5, "price": 0.0125, "order_type": "market"},
		{"venue": "deribit", "instrument": inst, "side": "long", "amount": 0.5, "price": 0.0125},
		{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0, "price": 0.0125},
		{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0.5, "price": -1},
		{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0.5, "price": 0.0125, "time_in_force": "forever"},
		{"venue": "deribit", "instrument": "BTC 27JUN", "side": "buy", "amount": 0.5, "price": 0.0125},
	}
	for _, args := range bad {
		callInvalid(t, f.cs, "venue_place_order", args)
	}
	if len(f.notifier.asked) != 0 || f.builds != 0 {
		t.Fatalf("invalid orders reached consent (%d) or the keychain (%d)", len(f.notifier.asked), f.builds)
	}
}

// Orders go to the default account's own network, mainnet included; the
// prompt says which.
func TestMainnetOrdersGoThroughConsent(t *testing.T) {
	f := newTradingFixture(t, approve)
	if err := f.accounts.SetDefault("deribit", "hedge"); err != nil {
		t.Fatal(err)
	}
	var out orderOut
	call(t, f.cs, "venue_place_order", buyArgs, &out)
	if out.Account.Network != "mainnet" || len(f.client.placed) != 1 || !strings.Contains(f.notifier.asked[0].Title, "MAINNET") {
		t.Fatalf("mainnet order: %+v, prompt %+v", out, f.notifier.asked)
	}
}

// BOSSMCP trades options only: a future's or perpetual's units aren't
// the ones the tools and the prompt speak. Cancelling stays open to any
// order, so nobody is stuck with one.
func TestOnlyOptions(t *testing.T) {
	f := newTradingFixture(t, approve)
	for _, name := range []string{"BTC-PERPETUAL", "BTC-27JUN25"} {
		args := map[string]any{"venue": "deribit", "instrument": name, "side": "buy", "amount": 10, "price": 95000}
		callInvalid(t, f.cs, "venue_place_order", args)
	}
	f.client.current = venue.Order{ID: "88", Instrument: "BTC-PERPETUAL", Side: "buy", State: "open", Price: 95000, Amount: 10}
	callInvalid(t, f.cs, "venue_amend_order", map[string]any{"venue": "deribit", "order_id": "88", "price": 96000})
	callInvalid(t, f.cs, "venue_amend_orders", map[string]any{"venue": "deribit", "amendments": []map[string]any{{"order_id": "88", "price": 96000}}})
	if len(f.notifier.asked) != 0 || len(f.client.placed)+len(f.client.amended) != 0 {
		t.Fatal("a non-option order reached consent or the venue")
	}
	var out orderOut
	call(t, f.cs, "venue_cancel_order", map[string]any{"venue": "deribit", "order_id": "88"}, &out)
	if len(f.client.cancelled) != 1 {
		t.Fatal("cancelling a perpetual order must still work")
	}
}

// An amendment keeps the order's post-only setting unless asked to change
// it, and the prompt shows a change.
func TestAmendKeepsPostOnly(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.client.current.PostOnly = true
	var out orderOut
	call(t, f.cs, "venue_amend_order", map[string]any{"venue": "deribit", "order_id": "77", "price": 0.013}, &out)
	if !f.client.amended[0].PostOnly || strings.Contains(f.notifier.asked[0].Body, "post-only") {
		t.Fatalf("amend dropped post-only: %+v, prompt %q", f.client.amended[0], f.notifier.asked[0].Body)
	}
	call(t, f.cs, "venue_amend_order", map[string]any{"venue": "deribit", "order_id": "77", "price": 0.013, "post_only": false}, &out)
	if f.client.amended[1].PostOnly || !strings.Contains(f.notifier.asked[1].Body, "post-only: sim → não") {
		t.Fatalf("explicit post_only=false: %+v, prompt %q", f.client.amended[1], f.notifier.asked[1].Body)
	}
	var b batchOut
	call(t, f.cs, "venue_amend_orders", map[string]any{"venue": "deribit", "amendments": []map[string]any{{"order_id": "77", "price": 0.013}}}, &b)
	if !f.client.amended[2].PostOnly {
		t.Fatalf("batch amend dropped post-only: %+v", f.client.amended[2])
	}
}

// No answer from the venue is not a rejection: the agent is told the
// outcome is unknown and how to find it out.
func TestOutcomeUnknown(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.client.err = &venue.UncertainError{Venue: "deribit", Method: "private/buy", Err: context.DeadlineExceeded}
	res, err := f.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "venue_place_order", Arguments: buyArgs})
	if err != nil || !res.IsError {
		t.Fatalf("res %+v err %v", res, err)
	}
	var e Error
	json.Unmarshal([]byte(toolText(res)), &e)
	if e.Code != CodeOutcomeUnknown || !strings.Contains(e.Message, "label bossmcp") || !strings.Contains(e.Message, "venue_get_trades") {
		t.Fatalf("error = %+v", e)
	}

	var out batchOut
	call(t, f.cs, "venue_place_orders", batchArgs(legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C")), &out)
	if out.Status != "unknown" || out.Results[0].Error.Code != CodeOutcomeUnknown || !out.Results[1].Skipped ||
		!strings.Contains(out.Results[0].Error.Message, "n1 ") {
		t.Fatalf("batch: %+v", out)
	}
}

// On mainnet, with BOSS's book available, the preview reaches the
// notification: same fixture numbers as venue's hand-computed test
// (buy 0.5 through a 0.0130 ask at $100k: premium $650 + fee $15).
func TestMainnetPreviewInPrompt(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.accounts.SetDefault("deribit", "hedge")
	now := time.Now()
	// Deribit's fee schedule, as the site quotes it: 0.03% of the
	// underlying, capped at 12.5% of the premium.
	f.trading.Quotes = newSite(t, []api.Quote{{
		Exchange: "deribit", Currency: "BTC", Instrument: inst, Right: "call", Strike: 100000,
		Expiry: now.Add(720 * time.Hour), Bid: 1200, Ask: 1300, Mid: 1250, BidSize: 5, AskSize: 3,
		Underlying: 100000, UpdatedAt: now, FeeRate: 0.0003, FeeCap: 0.125,
	}})
	args := map[string]any{"venue": "deribit", "instrument": inst, "side": "buy", "amount": 0.5, "price": 0.014}
	var out orderOut
	call(t, f.cs, "venue_place_order", args, &out)
	asked := f.notifier.asked[0]
	if !strings.Contains(asked.Title, "MAINNET") || !strings.Contains(asked.Body, "$665.00") || !strings.Contains(asked.Body, "executa agora") {
		t.Fatalf("prompt = %+v", asked)
	}
	if out.Preview.Market == nil || out.Preview.Market.TotalUSD != 665 {
		t.Fatalf("preview = %+v", out.Preview)
	}
}

func TestDetailsOpensWindowWithFullPreview(t *testing.T) {
	var shown string
	window := func(_ context.Context, _, text string) (bool, error) { shown = text; return true, nil }
	f := newTradingFixture(t, notify.Result{Outcome: notify.ActionInvoked, Action: "details"}, window)
	var out orderOut
	call(t, f.cs, "venue_place_order", buyArgs, &out)
	if !strings.Contains(shown, "Tipo: limit, good_til_cancelled, post-only não") || len(f.client.placed) != 1 {
		t.Fatalf("details window text = %q, placed %d", shown, len(f.client.placed))
	}
}

func TestCancelAndAmend(t *testing.T) {
	f := newTradingFixture(t, approve)
	var out orderOut
	call(t, f.cs, "venue_cancel_order", map[string]any{"venue": "deribit", "order_id": "77"}, &out)
	if len(f.client.cancelled) != 1 || out.Order.State != "cancelled" {
		t.Fatalf("cancel: %+v", f.client.cancelled)
	}
	// A cancel gets no Detalhes button (PROMPT.md Q3).
	if hasAction(f.notifier.asked[0], "details") || !strings.Contains(f.notifier.asked[0].Body, "77") {
		t.Fatalf("cancel prompt = %+v", f.notifier.asked[0])
	}

	call(t, f.cs, "venue_amend_order", map[string]any{"venue": "deribit", "order_id": "77", "price": 0.013}, &out)
	if a := f.client.amended[0]; a.Amount != 0.5 || a.Price != 0.013 {
		t.Fatalf("amend kept amount? %+v", a)
	}
	if code := callErr(t, f.cs, "venue_cancel_order", map[string]any{"venue": "deribit", "order_id": "nope"}); code != CodeVenueError {
		t.Fatalf("unknown order: %q", code)
	}
	if len(f.notifier.asked) != 2 {
		t.Fatalf("asked %d times; an unknown order must not reach consent", len(f.notifier.asked))
	}
}

func TestVenueErrorsAndUnsupported(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.client.err = &venue.Error{Venue: "deribit", Code: "10043", Message: "price_wrong_tick"}
	if code := callErr(t, f.cs, "venue_place_order", buyArgs); code != CodeVenueError {
		t.Fatalf("venue rejection: %q", code)
	}
	if code := callErr(t, f.cs, "venue_get_balances", map[string]any{"venue": "bybit"}); code != CodeVenueUnsupported {
		t.Fatalf("bybit: %q", code)
	}
	if code := callErr(t, f.cs, "venue_get_balances", map[string]any{"venue": "okx"}); code != CodeNoAccount {
		t.Fatalf("okx without an account: %q", code)
	}
}

func TestVenueReadsAreAuditedWithoutConsent(t *testing.T) {
	f := newTradingFixture(t, approve)
	var b balancesOut
	call(t, f.cs, "venue_get_balances", map[string]any{"venue": "deribit"}, &b)
	var o ordersOut
	call(t, f.cs, "venue_list_orders", map[string]any{"venue": "deribit"}, &o)
	if len(f.notifier.asked) != 0 || len(b.Balances) != 1 || len(o.Orders) != 1 {
		t.Fatalf("reads: asked %d, %+v %+v", len(f.notifier.asked), b, o)
	}
	for _, e := range f.entries(t) {
		if e.Decision != DecisionNA {
			t.Fatalf("read audited as %+v", e)
		}
	}
}

// The prompt follows BOSSMCP's UI language, not a fixed one.
func TestPromptLanguage(t *testing.T) {
	acc := secrets.Account{Venue: "deribit", Name: "main", Network: secrets.Mainnet}
	pv := venue.Preview{Venue: "deribit", Network: "mainnet", Instrument: inst, Side: venue.Sell, PriceUnit: "BTC", MarketUnavailable: "x"}
	r := venue.OrderRequest{Instrument: inst, Side: venue.Sell, Amount: 1, Price: 0.02}
	for lang, want := range map[string][]string{
		"en": {"SELL on Deribit (MAINNET — real money)", "at 0.02 BTC", "Account: main"},
		"es": {"VENTA en Deribit (MAINNET — dinero real)", "Cuenta: main"},
		"pt": {"VENDA na Deribit (MAINNET — dinheiro real)", "Conta: main"},
	} {
		p := orderPrompt(lang, acc, pv, r)
		for _, w := range want {
			if !strings.Contains(p.Title+"\n"+p.Body, w) {
				t.Errorf("%s prompt lacks %q:\n%s\n%s", lang, w, p.Title, p.Body)
			}
		}
	}
}

// precheckClient is a venue whose adapter can refuse an order up front
// (OKX's whole-contract sizes).
type precheckClient struct {
	*fakeClient
	err error
}

func (p precheckClient) Precheck(context.Context, venue.OrderRequest) error { return p.err }

// What a venue would refuse is refused before the user is asked: the
// adapter's precheck, a time in force it lacks, a post-only change its
// amend can't make.
func TestVenueRulesRefusedBeforeConsent(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.trading.NewClient = func(string, secrets.Network, secrets.Credential) (venue.Client, error) {
		return precheckClient{f.client, &venue.Error{Venue: "okx", Code: "size", Message: "use a multiple of 0.01 coin"}}, nil
	}
	callInvalid(t, f.cs, "venue_place_order", buyArgs)
	callInvalid(t, f.cs, "venue_place_orders", batchArgs(legs(inst)))
	callInvalid(t, f.cs, "venue_amend_order", map[string]any{"venue": "deribit", "order_id": "77", "amount": 0.015})

	f.trading.NewClient = func(string, secrets.Network, secrets.Credential) (venue.Client, error) { return f.client, nil }
	gtd := map[string]any{"venue": "bybit", "instrument": inst, "side": "buy", "amount": 0.5, "price": 1250, "time_in_force": "good_til_day"}
	callInvalid(t, f.cs, "venue_place_order", gtd)
	f.client.current.PostOnly = true
	callInvalid(t, f.cs, "venue_amend_order", map[string]any{"venue": "bybit", "order_id": "77", "price": 1300, "post_only": false})
	callInvalid(t, f.cs, "venue_amend_orders", map[string]any{"venue": "bybit", "amendments": []map[string]any{{"order_id": "77", "price": 1300, "post_only": false}}})
	if len(f.notifier.asked) != 0 || len(f.client.placed)+len(f.client.amended) != 0 {
		t.Fatalf("a refused order reached consent (%d) or the venue", len(f.notifier.asked))
	}
	// Leaving post_only out keeps it, which Bybit can do.
	var out orderOut
	call(t, f.cs, "venue_amend_order", map[string]any{"venue": "bybit", "order_id": "77", "price": 1300}, &out)
	if len(f.client.amended) != 1 || !f.client.amended[0].PostOnly {
		t.Fatalf("amended = %+v", f.client.amended)
	}
}

// Once approved, an order is seen through: the AI client giving up on the
// call must not cut the venue request in half.
func TestApprovedOrderOutlivesTheCall(t *testing.T) {
	f := newTradingFixture(t, approve)
	ctx, cancel := context.WithCancel(context.Background())
	seen := make(chan error, 2)
	f.client.during = func(c context.Context) {
		cancel()
		time.Sleep(100 * time.Millisecond)
		seen <- c.Err()
	}
	f.cs.CallTool(ctx, &sdk.CallToolParams{Name: "venue_place_orders", Arguments: batchArgs(legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C"))})
	for i := range 2 {
		select {
		case err := <-seen:
			if err != nil {
				t.Fatalf("order %d: the venue request was cancelled with the call: %v", i, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("order %d was never sent", i)
		}
	}
}

// The name is shown in the prompt, so only the venues' own alphabet gets
// there.
func TestInstrumentNameAlphabet(t *testing.T) {
	f := newTradingFixture(t, approve)
	for _, name := range []string{"<b>BTC</b>-27JUN25-90000-C", "BTC-27JUN25-90000\u202e-C", "BTC-27JUN25-90000\u00a0x-C"} {
		callInvalid(t, f.cs, "venue_place_order", map[string]any{"venue": "deribit", "instrument": name, "side": "buy", "amount": 1, "price": 0.01})
	}
	if len(f.notifier.asked) != 0 {
		t.Fatal("a made-up instrument name reached the prompt")
	}
}
