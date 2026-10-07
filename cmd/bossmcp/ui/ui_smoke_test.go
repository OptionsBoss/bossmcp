package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crgimenes/glaze"
	"github.com/zalando/go-keyring"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
)

// These drive the real windows -- WebKitGTK on this display, the JS
// bridge, the pages' own scripts -- by evaluating JS in them the way a
// click would. They open windows on screen, so they only run when asked:
//
//	BOSSMCP_UI_SMOKE=1 go test ./cmd/bossmcp/ui -run Smoke -v
var (
	smokeOnce sync.Once
	smoke     *UI
)

// smokeUI returns the one UI loop the whole test binary shares: GTK lives
// on the first thread that initialized it, so a second loop on another
// thread aborts the process -- the same reason the daemon has exactly one.
func smokeUI(t *testing.T) *UI {
	t.Helper()
	if os.Getenv("BOSSMCP_UI_SMOKE") == "" {
		t.Skip("set BOSSMCP_UI_SMOKE=1 to open real windows")
	}
	smokeOnce.Do(func() {
		smoke = New("pt")
		go smoke.Loop(context.Background()) // glaze pins this goroutine to its OS thread
	})
	return smoke
}

// evalUntil keeps evaluating js in the open window until stop is closed.
// js must guard itself to act once per page and only once the page has
// loaded: an Eval can land before SetHtml's document replaces about:blank.
func evalUntil(u *UI, js string, stop <-chan struct{}) {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			u.mu.Lock()
			w := u.cur
			u.mu.Unlock()
			if w != nil {
				w.Dispatch(func() { w.Eval(js) })
			}
		}
	}
}

// once wraps a script so evalUntil runs it a single time per loaded page.
func once(ready, body string) string {
	return `if (!window.__smoke && document.readyState === 'complete' && ` + ready + `) { window.__smoke = 1; ` + body + ` }`
}

func closeWindow(u *UI) {
	u.mu.Lock()
	w := u.cur
	u.mu.Unlock()
	if w != nil {
		w.Terminate()
	}
}

func TestSmokeAccountsWizard(t *testing.T) {
	u := smokeUI(t)
	keyring.MockInit()
	store, err := secrets.Open(filepath.Join(t.TempDir(), "cfg"))
	if err != nil {
		t.Fatal(err)
	}
	report := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- u.show(context.Background(), "accounts", "smoke", 760, 640, func(w glaze.WebView) error {
			if err := w.Bind("bossReport", func(s string) error { report <- s; return nil }); err != nil {
				return err
			}
			return u.accountsBuild(store)(w)
		})
	}()

	// Fill and submit the form exactly as a person would, then report
	// what the page shows afterwards, credential fields included.
	stop := make(chan struct{})
	defer close(stop)
	go evalUntil(u, once("document.getElementById('add')", `
		setTimeout(async () => {
			const f = document.getElementById('add');
			f.venue.value = 'okx'; f.venue.dispatchEvent(new Event('change'));
			f.name.value = 'principal';
			f.querySelector('input[value=testnet]').checked = true;
			f.apiKey.value = 'KEY-smoke-111'; f.secret.value = 'SECRET-smoke-222';
			f.passphrase.value = 'PASS-smoke-333';
			f.requestSubmit();
			setTimeout(() => bossReport(document.body.innerText + '|' + f.apiKey.value + f.secret.value + f.passphrase.value), 800);
		}, 100);`), stop)
	var pageText string
	select {
	case pageText = <-report:
	case <-time.After(10 * time.Second):
		t.Fatal("page never reported back")
	}
	closeWindow(u)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	acc, err := store.Get("okx", "principal")
	if err != nil || acc.Network != secrets.Testnet || !store.IsDefault("okx", "principal") {
		t.Fatalf("account not saved as default testnet: %+v %v", acc, err)
	}
	c, err := secrets.GetCredential("okx", "principal")
	if err != nil || c.APIKey != "KEY-smoke-111" || c.Passphrase != "PASS-smoke-333" {
		t.Fatalf("credential not stored: %v", err)
	}
	if !strings.Contains(pageText, "principal") || !strings.Contains(pageText, "Conta salva") {
		t.Fatalf("page didn't list the new account:\n%s", pageText)
	}
	if strings.Contains(pageText, "smoke-") {
		t.Fatalf("credential still on the page after saving:\n%s", pageText)
	}
}

func TestSmokeConsentWindow(t *testing.T) {
	u := smokeUI(t)
	ask := func(ctx context.Context, js string) bool {
		t.Helper()
		res := make(chan bool, 1)
		go func() {
			ok, err := u.AskConsent(ctx, "BOSSMCP: teste", `conta “<b>x</b>” & companhia`)
			if err != nil {
				t.Error(err)
			}
			res <- ok
		}()
		stop := make(chan struct{})
		defer close(stop)
		if js != "" {
			go evalUntil(u, once("document.getElementById('approve')", js), stop)
		}
		select {
		case ok := <-res:
			return ok
		case <-time.After(15 * time.Second):
			t.Fatal("AskConsent never returned")
		}
		return false
	}

	// The approve button must ignore a click during its first second.
	early := `document.getElementById('approve').click();
		setTimeout(() => document.getElementById('deny').click(), 300);`
	if ask(context.Background(), early) {
		t.Fatal("an immediate click on Aprovar counted")
	}
	if !ask(context.Background(), `setTimeout(() => document.getElementById('approve').click(), 1300);`) {
		t.Fatal("Aprovar after the delay didn't approve")
	}
	// The AI-chosen text is escaped, not rendered as markup.
	if ask(context.Background(), `setTimeout(() => {
			if (document.querySelector('p b')) bossDecide(true); else document.getElementById('deny').click();
		}, 200);`) {
		t.Fatal("prompt body was rendered as HTML")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if ask(ctx, "") {
		t.Fatal("timed-out consent approved")
	}
}

func TestSmokeHistoryWindow(t *testing.T) {
	u := smokeUI(t)
	path := filepath.Join(t.TempDir(), "audit.log")
	os.WriteFile(path, []byte(`{"ts":"2026-10-01T10:00:00Z","action":"venue_place_order","params":{"venue":"deribit","instrument":"X<b>"},"decision":"approved","consent_id":"a","latency_ms":2}
{"ts":"2026-10-02T10:00:00Z","action":"venue_place_order","params":{"venue":"deribit"},"decision":"timeout","reason":"consent_timeout","latency_ms":3}
`), 0o600)
	report := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- u.show(context.Background(), "history", "smoke", 980, 640, func(w glaze.WebView) error {
			if err := w.Bind("bossReport", func(s string) error { report <- s; return nil }); err != nil {
				return err
			}
			return u.historyBuild(path)(w)
		})
	}()
	stop := make(chan struct{})
	defer close(stop)
	go evalUntil(u, once("document.querySelectorAll('#rows tr').length > 0",
		`bossReport(document.querySelectorAll('#rows tr').length + '|' + document.getElementById('rows').innerText + '|' + document.querySelectorAll('#rows b').length)`), stop)
	var got string
	select {
	case got = <-report:
	case <-time.After(10 * time.Second):
		t.Fatal("history page never rendered rows")
	}
	closeWindow(u)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Two rows, newest first, decisions in Portuguese, and the instrument
	// with markup in it shown as text, never rendered.
	if !strings.HasPrefix(got, "2|") || !strings.Contains(got, "sem resposta") || !strings.Contains(got, "aprovado") ||
		strings.Index(got, "sem resposta") > strings.Index(got, "aprovado") || !strings.HasSuffix(got, "|0") {
		t.Fatalf("history page: %q", got)
	}
}
