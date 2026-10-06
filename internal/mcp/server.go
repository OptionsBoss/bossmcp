// Package mcp is BOSSMCP's MCP server: the tools and resources an AI
// client sees: the site's content, read-only (PROMPT.md §5.1/§5.4), and
// the user's venue accounts behind the consent gate (§5.2/§5.3).
//
// The package is named after what it serves; the SDK it builds on is
// imported as sdk to keep the two apart.
package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/i18n"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
)

const instructions = `BOSSMCP exposes the content of BOSS (trumae.tech), a reference site for
option strategies on crypto venues (Deribit, OKX, Bybit): ~58 strategies,
knowledge-base articles on options concepts and Greeks, and a glossary.
Use trumae_search or trumae_list_strategies to find a strategy and
trumae_get_strategy to read it; trumae_get_concept and trumae_get_glossary
explain terms. Every tool takes an optional lang (en, es, pt). The content
is educational, not investment advice.

account_list_accounts shows the one account per venue BOSSMCP acts
through. Anything that changes state (account_set_default) asks the user
in a desktop notification first and fails with consent_denied or
consent_timeout if they don't approve; don't retry a denied action unless
the user asks you to.`

// Config is what NewServer wires the tools to.
type Config struct {
	Version string
	// Lang is the language BOSSMCP answers in when a call doesn't ask
	// for one.
	Lang i18n.Lang
	// Accounts and Consent enable the account_* tools; leaving Accounts
	// nil serves the consultative tools alone.
	Accounts *secrets.Store
	Consent  *Consent
	// Audit, when set, records every tool call.
	Audit *Audit
}

// NewServer builds the MCP server.
func NewServer(cfg Config) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "bossmcp", Title: "BOSSMCP", Version: cfg.Version},
		&sdk.ServerOptions{Instructions: instructions})
	addConsultTools(s, cfg.Lang, cfg.Audit)
	addResources(s, cfg.Lang)
	if cfg.Accounts != nil {
		addAccountTools(s, cfg.Accounts, cfg.Consent, cfg.Audit)
	}
	return s
}

// Serve runs one MCP session per connection accepted on ln until ctx is
// done, then closes the listener and every open session. Each connection
// is a `bossmcp bridge` relaying one AI client's stdio (PROMPT.md §0), so
// several clients -- Claude Desktop and Claude Code at once, say -- each
// get their own session against the same daemon.
func Serve(ctx context.Context, s *sdk.Server, ln net.Listener) error {
	var (
		mu       sync.Mutex
		sessions = map[*sdk.ServerSession]bool{}
		wg       sync.WaitGroup
	)
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	defer func() {
		mu.Lock()
		for ss := range sessions {
			ss.Close()
		}
		mu.Unlock()
		wg.Wait()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		ss, err := s.Connect(ctx, &sdk.IOTransport{Reader: conn, Writer: conn}, nil)
		if err != nil {
			slog.Warn("mcp session failed to start", "err", err)
			conn.Close()
			continue
		}
		mu.Lock()
		sessions[ss] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := ss.Wait()
			slog.Debug("mcp session ended", "id", ss.ID(), "err", err)
			mu.Lock()
			delete(sessions, ss)
			mu.Unlock()
		}()
	}
}
