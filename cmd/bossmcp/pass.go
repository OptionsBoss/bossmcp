package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/cmd/bossmcp/ui"
	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/site"
)

// passManager is the daemon's one view of the BOSS pass: the site client
// asks it for the pass on every call, the tray window and the order gate
// read and change it. The keychain is read at most every passTTL (a
// D-Bus round trip per API call would be wasteful), and a change made
// here is seen at once; one made by `bossmcp pass set` in another
// process within passTTL.
type passManager struct {
	site *site.Client

	mu      sync.Mutex
	token   string
	readAt  time.Time
	onClear func()
}

const passTTL = 30 * time.Second

func newPassManager(c *site.Client) *passManager {
	m := &passManager{site: c}
	c.SetPassSource(m.get)
	return m
}

func (m *passManager) get() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if time.Since(m.readAt) < passTTL {
		return m.token
	}
	tok, err := secrets.GetPass()
	if err != nil && !errors.Is(err, secrets.ErrNoPass) {
		// A locked keychain: keep what we had rather than drop the pass.
		return m.token
	}
	m.token, m.readAt = tok, time.Now()
	return m.token
}

func (m *passManager) set(tok string) {
	m.mu.Lock()
	m.token, m.readAt = tok, time.Now()
	m.mu.Unlock()
}

// Status is the tray window's view.
func (m *passManager) Status(ctx context.Context) ui.PassView {
	v := ui.PassView{Set: m.get() != ""}
	if !v.Set {
		v.Checkout = m.site.Checkout(ctx)
		return v
	}
	st, err := m.site.PassStatus(ctx, "")
	return m.view(ctx, v, st, err)
}

func (m *passManager) view(ctx context.Context, v ui.PassView, st api.PassStatus, err error) ui.PassView {
	var ce *api.Error
	switch {
	case errors.As(err, &ce):
		v.Error, v.Checkout = ce.Code, ce.Checkout
	case errors.Is(err, site.ErrNoV2):
		v.Error = "no_v2"
	case err != nil:
		v.Error = "offline"
	default:
		v.Plan, v.Founder = st.Plan, st.Founder
		v.Expires = st.Expires.Local().Format("2006-01-02")
		v.QuotaLimit, v.QuotaUsed = st.QuotaLimit, st.QuotaUsed
		v.ResetAt = st.ResetAt.Local().Format("15:04")
	}
	if v.Checkout == "" && (v.Error != "" || v.Plan != api.PlanProMCP) {
		v.Checkout = m.site.Checkout(ctx)
	}
	return v
}

// Save checks tok with the site, then keeps it. A pass the site rejects
// is not kept; one the site couldn't be asked about is (Error says so).
func (m *passManager) Save(ctx context.Context, tok string) (ui.PassView, error) {
	tok = strings.TrimSpace(tok)
	st, err := m.site.PassStatus(ctx, tok)
	var ce *api.Error
	if errors.As(err, &ce) && (ce.Code == api.CodePassInvalid || ce.Code == api.CodePassRequired) {
		return ui.PassView{Error: ce.Code}, nil
	}
	if err := secrets.SetPass(tok); err != nil {
		return ui.PassView{}, err
	}
	m.set(tok)
	return m.view(ctx, ui.PassView{Set: true}, st, err), nil
}

func (m *passManager) Clear(ctx context.Context) (ui.PassView, error) {
	if err := secrets.ClearPass(); err != nil {
		return ui.PassView{}, err
	}
	m.set("")
	return m.Status(ctx), nil
}

// runPassCmd is `bossmcp pass set|show|clear`, for people who prefer a
// terminal to the tray window. It talks to the site directly; a running
// daemon picks the change up within passTTL.
func runPassCmd(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bossmcp pass set|show|clear [-site-url URL]")
	}
	cmd := args[0]
	fs := flag.NewFlagSet("bossmcp pass "+cmd, flag.ExitOnError)
	siteURL := fs.String("site-url", site.DefaultURL, "the BOSS site to check the pass with")
	fs.Parse(args[1:])
	m := newPassManager(site.New(*siteURL))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var v ui.PassView
	var err error
	switch cmd {
	case "set":
		var tok string
		if tok, err = readPass(); err != nil {
			return err
		}
		if v, err = m.Save(ctx, tok); err != nil {
			return err
		}
		if v.Error == api.CodePassInvalid || v.Error == api.CodePassRequired {
			return errors.New("the site doesn't accept that pass; nothing was saved")
		}
	case "show":
		v = m.Status(ctx)
	case "clear":
		if v, err = m.Clear(ctx); err != nil {
			return err
		}
		fmt.Println("pass removed")
	default:
		return fmt.Errorf("unknown pass command %q (set, show or clear)", cmd)
	}
	printPass(v)
	return nil
}

func readPass() (string, error) {
	fmt.Fprint(os.Stderr, "paste your BOSS pass and press Enter: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return line, nil
}

func printPass(v ui.PassView) {
	switch {
	case !v.Set:
		fmt.Println("no BOSS pass set")
	case v.Error == "offline":
		fmt.Println("pass set; the site couldn't be reached to check it")
	case v.Error == "no_v2":
		fmt.Println("pass set; this site predates passes")
	case v.Error != "":
		fmt.Println("pass set, but the site says:", v.Error)
	default:
		fmt.Printf("plan %s, valid until %s, today %d of %d calls (resets %s)\n", v.Plan, v.Expires, v.QuotaUsed, v.QuotaLimit, v.ResetAt)
		if v.Founder {
			fmt.Println("founder ★")
		}
	}
	if v.Checkout != "" {
		fmt.Println("get or renew a pass:", v.Checkout)
	}
}
