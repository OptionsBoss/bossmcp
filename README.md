# BOSSMCP

BOSSMCP is a small desktop daemon that sits between an AI assistant
(Claude Desktop, Claude Code, opencode or any MCP client) and your crypto-options
venue accounts. It gives the AI two things:

- **Knowledge:** BOSS's options strategies, knowledge-base articles and
  glossary, read live from [trumae.tech](https://trumae.tech)'s API.
- **Hands, with a leash:** read your positions, balances and open orders,
  and place, change or cancel limit orders. **Every action that changes
  something waits for you to click "Approve"** on a desktop notification
  (Linux) or a BOSSMCP window (macOS), showing a preview first. Without that click, nothing happens.

See what you can ask it, with examples, at
[trumae.tech/mcp](https://trumae.tech/mcp).

Your API keys never leave your machine. They live in the system keychain
and never reach the AI, the logs or the network, except in the signed
request to your own venue.

> Linux and macOS; Windows is experimental (see below). Orders go to options on **Deribit, OKX and Bybit**,
> on testnet or **mainnet (real money)** accounts: the account you set as
> default decides, and every approval says which. Deribit's order path
> has been tried on testnet; OKX's and Bybit's are tested only against
> simulated venues so far -- try them with a demo/testnet account first.

## Requirements (Linux)

- A desktop session with:
  - **WebKitGTK** (`libwebkit2gtk-4.1-0` or `libwebkitgtk-6.0-4`), for
    BOSSMCP's windows;
  - a **Secret Service** keychain (GNOME Keyring, KWallet, KeePassXC…);
  - a **notification server** that shows buttons (GNOME, KDE, XFCE,
    dunst, mako…). Without buttons, BOSSMCP asks in its own window;
  - a **tray host**. KDE and XFCE have one. On GNOME, install the
    *AppIndicator and KStatusNotifierItem Support* extension. Ubuntu
    ships it. Without a tray, BOSSMCP still runs; you just don't see the
    icon.
- Network access to `https://trumae.tech` (or your own BOSS site, see
  `-site-url`).

## Requirements (macOS)

- macOS 12 or later, Apple silicon or Intel. WebKit, the Keychain and the
  menu bar are part of the system; there is nothing else to install.
- Network access to `https://trumae.tech` (or your own BOSS site).

BOSSMCP lives in the **menu bar** (no Dock icon). Approvals happen in a
BOSSMCP window that comes to the front, not in a notification: macOS only
gives notification buttons to signed app bundles, and only keeps them on
screen if you pick the "Alerts" style.

The binary is pure Go (no cgo) and statically linked. It loads the system
WebKit at run time and bundles none.

## Requirements (Windows, experimental)

- Windows 10 or 11, x86-64, with the **WebView2 runtime** (part of
  Windows 11 and of current Windows 10; otherwise install it from
  Microsoft). Accounts go to the **Windows Credential Manager**.
- Not tried on a real Windows machine yet. Missing so far: the tray
  icon, desktop notifications (every approval waits in a BOSSMCP window
  instead), start at login, and the socket's check of which local
  process connects (only `%APPDATA%\bossmcp`'s own permissions guard
  it). Try it with a testnet/demo account first.
- Without a tray, the **Accounts** window opens only on the very first
  run. To open it again, quit BOSSMCP (Ctrl+C in its console), delete
  `%APPDATA%\bossmcp\prefs.json` and start it again. Your accounts and
  pass are kept; the language and approval-timeout preferences go back
  to their defaults.

## Install

Download `bossmcp-linux-amd64` (or `-arm64`) from the
[releases](https://github.com/OptionsBoss/bossmcp/releases) page, check it against
`SHA256SUMS`, then:

```sh
install -m 755 bossmcp-linux-amd64 ~/.local/bin/bossmcp
bossmcp &
```

On Windows (experimental), download `bossmcp-windows-amd64.exe`, check
it with `Get-FileHash bossmcp-windows-amd64.exe` against `SHA256SUMS`,
put it in a folder of yours (e.g. `%LOCALAPPDATA%\Programs\bossmcp\bossmcp.exe`)
and run it; leave its console open while you use it. Point your AI client
at that full path, with `bridge` as the argument.

Or build from source, which needs Go and no C compiler:

```sh
git clone https://github.com/OptionsBoss/bossmcp && cd bossmcp
CGO_ENABLED=0 go build -o ~/.local/bin/bossmcp ./cmd/bossmcp
```

or `CGO_ENABLED=0 go install github.com/OptionsBoss/bossmcp/cmd/bossmcp@latest`.

On macOS, build from source the same way (there is no release binary
yet), into a directory of yours such as `~/bin`:

```sh
mkdir -p ~/bin && CGO_ENABLED=0 go build -o ~/bin/bossmcp ./cmd/bossmcp
~/bin/bossmcp &
```

On its first run, BOSSMCP:

- opens the **Accounts** window, so you can add a venue account (see
  below);
- registers itself to **start at login** (Linux: an XDG autostart entry;
  macOS: `~/Library/LaunchAgents/tech.trumae.bossmcp.plist`). Turn that
  off from the tray ("Start at login").

## Connect your AI

The AI client starts `bossmcp bridge`, which relays to the running daemon.

**Claude Code:**

```sh
claude mcp add bossmcp -- ~/.local/bin/bossmcp bridge
```

**Claude Desktop** (`~/.config/Claude/claude_desktop_config.json`; on
macOS `~/Library/Application Support/Claude/claude_desktop_config.json`,
with your own absolute path, e.g. `/Users/you/bin/bossmcp`):

```json
{
  "mcpServers": {
    "bossmcp": { "command": "/home/you/.local/bin/bossmcp", "args": ["bridge"] }
  }
}
```

**opencode** (`~/.config/opencode/opencode.json` for every project, or an
`opencode.json` in a project's root for just that one):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "bossmcp": {
      "type": "local",
      "command": ["/home/you/.local/bin/bossmcp", "bridge"],
      "enabled": true
    }
  }
}
```

`command` runs without a shell, so `~` isn't expanded. Give the absolute
path, or just `"bossmcp"` if it's on your `PATH`. If the file already has
an `"mcp"` block, add the `"bossmcp"` entry inside it. Restart opencode,
then `opencode mcp list` should show `bossmcp` as connected. Orders and
other changes still wait for your click on the desktop notification:
opencode's own tool approvals don't replace BOSSMCP's consent.

The daemon must be running, from the tray or autostart. If it isn't,
`bridge` exits with a clear error and the client shows the server as
failed.

## Add an account

Tray → **Accounts…** → choose the venue, give the account a name, choose
**Testnet** or **Mainnet** (there is no default), and paste the API key
and secret. OKX also needs its passphrase.

- Create the key with **read and trade permissions only. Never enable
  withdrawals.** For Deribit testnet: test.deribit.com → Account → API,
  scopes `trade:read_write` and `account:read`. For OKX, a **Testnet**
  account is a demo-trading key (OKX → Demo trading → API); for Bybit, a
  key from testnet.bybit.com. Bybit orders need a unified trading account.
- The first account on a venue becomes its **default**. The AI only sees
  and uses each venue's default account, by name and network, never its
  credential.

## BOSS pass

Learning content and market data are free, under a daily quota. The
scanner (`market_scan`), paper analysis (`paper_analyze`,
`paper_suggest_adjustments`) and placing orders need a **BOSS Pro + MCP
pass**, bought with USDC at the checkout the BOSS site links to; no
account or e-mail. Add it from the tray icon (**BOSS pass…**: paste it,
see the plan, the expiry and today's quota) or in a terminal:

```sh
bossmcp pass set     # paste the pass; the site checks it before it is kept
bossmcp pass show
bossmcp pass clear
```

The pass lives in the system keychain, like venue keys, and goes to the
BOSS site with every API call. Cancelling and amending orders never need
it: an expired pass can't leave you stuck in a position.

## What the AI can do

| Tool | What it does | Asks you first? |
|---|---|---|
| `bossmcp_status` | What BOSSMCP can do right now: venues it can trade, each venue's default account and network, the networks orders may go to, the consent timeout, and whether the BOSS site answers | No |
| `trumae_list_strategies`, `trumae_get_strategy`, `trumae_search`, `trumae_get_concept`, `trumae_list_articles`, `trumae_get_glossary` | BOSS content, in en/es/pt | No |
| `market_scan` | BOSS's **scanner**: every scanned strategy built at live prices across venues, underlyings and expiries, scored after execution costs (net cost or credit, max profit/loss, reward/risk, probability of profit, delta) and ranked. Filters: venue, underlying, market view, proficiency, strategy, days to expiry, ranking. Each candidate has its legs by instrument (ready for `paper_analyze`) and a `url` to its strategy page set to it; plus the scanner page with the same filters | No |
| `trumae_page_url` | A link to the BOSS site page that shows it live, already set up: a strategy page on a venue, expiry and strike, the scanner with filters, a dashboard, an article. Content, market and paper answers also carry their own `url` | No |
| `paper_analyze` | BOSS's paper trading analysis of a structure: P&L if closed now, Greeks, max profit/loss, breakevens, probability of profit, margin, and **signals** (tested short leg, high margin use, gamma near expiry, most of the profit captured). Hypothetical legs, a real position with its fills, or an earlier result. Its `url` opens it in the site's paper trading | No (simulation) |
| `paper_suggest_adjustments` | Prices the alternatives, adjustments (close or move a leg, add a wing, convert into a strategy, delta-hedge) or rolls to later expiries, against keeping and closing: trades, cost and the position each leaves | No (simulation) |
| `market_list_markets`, `market_list_expiries`, `market_get_chain`, `market_get_quote` | Live market structure from the BOSS site: venues and underlyings, expiry dates, an expiry's chain around the money, one instrument's book. Prices come in the unit an order takes (BTC on Deribit and OKX, USDC/USDT on Bybit) and in USD. This is **mainnet** data | No |
| `account_list_accounts` | Your default account per venue | No |
| `account_set_default` | Switch a venue's default account | **Yes** |
| `venue_get_positions`, `venue_get_balances`, `venue_list_orders` | Read the default account | No |
| `venue_get_trades`, `venue_get_settlements` | Trade history of the default account on **Deribit, OKX and Bybit**: fills (price, size, fee, maker/taker, the venue's realized P&L per fill where it reports one) and option expiries/exercises, in a window of up to 90 days, newest first. For P&L and post-mortems | No |
| `venue_place_order`, `venue_amend_order` | Limit orders on options only (no futures or perpetuals), with a preview and a "Details" button. Amending keeps the order's post-only setting unless asked otherwise | **Yes** |
| `venue_cancel_order` | Cancel an open order | **Yes** |
| `venue_place_orders`, `venue_cancel_orders`, `venue_amend_orders` | The same, for up to 8 orders at once (every leg of a structure): **one** notification lists them all, with the estimated net cost or credit | **Yes, once for the whole list** |

Content is also available as resources: every strategy and article is
listed by name (`trumae://strategies/{slug}`, `trumae://articles/{group}/{slug}`),
so your client can attach them. `trumae://concepts/{key}` and
`trumae://glossary/{term}` work too.

Tool arguments are typed: venues, sides, order types, time-in-force and
languages are enums, and sizes and prices must be positive. A malformed
call is refused before it reaches BOSSMCP, with a message that names the
field. On connect, the AI also receives instructions: the recommended
flow, the rules it must follow before anything that changes state, and
what each error code means.

### Prompts

BOSSMCP also offers ready-made requests. Clients that support MCP prompts
list them; Claude Code, for instance, shows them as slash commands named
`/mcp__bossmcp__<prompt>`:

| Prompt | Arguments | What it does |
|---|---|---|
| `find_opportunities` | `direction?`, `currency?`, `venue?`, `max_dte?`, `lang?` | Runs the scanner for a market view, tabulates the best-ranked structures with links, explains how the top ones differ, and paper-simulates the one you pick. Never places orders |
| `explain_strategy` | `strategy`, `lang?` | Explains a strategy from BOSS's content: when to use it, legs, risk and reward. Never touches your account |
| `review_account` | `venue?` | Summarizes balances, positions and open orders, and flags anything that needs attention. Read only |
| `plan_strategy_orders` | `strategy`, `venue?`, `currency?`, `expiry?`, `size?` | Turns a strategy into concrete, priced limit orders, waits for your go-ahead in the chat, then places all the legs in one batch, with a single approval |

An order's amount is always in **the underlying coin** (`0.1` = 0.1 BTC),
on every venue: BOSSMCP converts to and from OKX's contracts (0.01 BTC
each on BTC-USD, so OKX amounts are multiples of that). The price is in
the venue's unit: coin per coin on Deribit and OKX (`0.0125`, not USD),
USDC or USDT on Bybit.

| | Deribit | OKX | Bybit |
|---|---|---|---|
| Time in force | GTC, good-til-day, FOK, IOC | GTC, FOK, IOC | GTC, FOK, IOC |
| Post-only | any | only with GTC | only with GTC |
| Amend changes post-only | yes | no | no |
| Cancel/amend take effect | at once | shortly after (`cancel_requested`) | shortly after (`cancel_requested`) |

## Examples

You ask in plain language. The AI picks the tools. Each example below
shows what it calls and what you see. Every answer ends with BOSSMCP's
disclaimer (see [Safety model](#safety-model)); the examples leave it out
for brevity.

### 1. Learn a strategy

> *"What's a short iron condor, when would I use it, and how is it
> built?"*

The AI calls `trumae_search` with `condor`, then
`trumae_get_strategy {"slug": "short-iron-condor"}`. It answers from
BOSS's own text: the description, context, risk profile, pros and cons,
the effect of time and volatility, and the four legs (`Long 1× Put ATM-2`,
`Short 1× Put ATM-1`, `Short 1× Call ATM+1`, `Long 1× Call ATM+2`). It
can follow the look-alike strategies through `trumae://strategies/...`
links.

### 2. A concept, in another language

> *"O que é vega? Explique em português."*

`trumae_get_concept {"key": "vega", "lang": "pt"}` returns the whole
knowledge-base article as markdown, in Portuguese. Start BOSSMCP with
`-lang pt` (or set `"lang": "pt"` in `prefs.json`) to make Portuguese the
default for every answer, and for BOSSMCP's own menus and prompts.

### 3. Check your account

> *"How does my Deribit account look? Balances, open positions and
> orders."* (or run the `review_account` prompt)

The AI calls `account_list_accounts`, then `venue_get_balances`,
`venue_get_positions` and `venue_list_orders` with `{"venue": "deribit"}`.
Reads need no approval, and every one is in **History…**. You get
something like:

```
{"account": {"venue": "deribit", "account_name": "testnet", "network": "testnet"},
 "balances": [{"currency": "BTC", "equity": 99.9998, "available_funds": 99.9998, ...},
              {"currency": "USDC", "equity": 100532.60, ...}]}
```

Currencies with nothing in them are left out.

### 4. Place an order and approve it

> *"Buy 0.1 BTC-9OCT26-85500-C at 0.002 BTC, post-only."*

The AI calls:

```
venue_place_order {"venue": "deribit", "instrument": "BTC-9OCT26-85500-C",
                   "side": "buy", "amount": 0.1, "price": 0.002, "post_only": true}
```

Nothing is sent yet. A notification appears on your desktop:

```
BOSSMCP: BUY on Deribit (testnet)
BUY 0.1 BTC-9OCT26-85500-C at 0.002 BTC
Account: testnet
No price comparison: testnet order (BOSS's market data is mainnet's).
                                  [ Approve ]  [ Reject ]  [ Details ]
```

**Details** opens the full preview. For a mainnet order, the preview
includes BOSS's live book, whether the limit crosses it, the premium,
the estimated fee and the total in USD.

- Click **Approve** and the order goes to Deribit. The AI gets the venue's
  answer back: `order_id`, `state: "open"`, and `label: "bossmcp…"`, the
  same id as the History entry.
- Click **Reject**, dismiss the notification, or let it time out, and the
  AI gets `consent_denied` or `consent_timeout`. Nothing was sent.

### 5. Change or cancel it

> *"Move that order to 0.0025."* / *"Cancel it."*

`venue_amend_order {"venue": "deribit", "order_id": "…", "price": 0.0025}`
and `venue_cancel_order {"venue": "deribit", "order_id": "…"}`. Each one
asks you again, with its own notification: "change order on Deribit"
shows the order now and what it becomes, and "cancel order on Deribit"
shows the order being cancelled. One approval covers exactly one action.

### 6. From a strategy to orders

> *"Set up a small bull call spread on BTC for this Friday on Deribit
> testnet. Show me the legs and prices first."*
>
> or run the `plan_strategy_orders` prompt with strategy `bull call spread`,
> expiry `2026-10-09` and size `0.1`.

1. `bossmcp_status` confirms Deribit trading and your default testnet
   account.
2. `trumae_get_strategy {"slug": "bull-call-spread"}` gives the
   structure: buy a call, sell a higher-strike call, same expiry.
3. `market_list_expiries` finds Friday's date. `market_get_chain`
   returns the strikes around the money with real instrument names and
   prices, e.g. `BTC-9OCT26-84500-C` bid 0.0155 / ask 0.0170 BTC.
4. The AI shows you a table with each leg's instrument, side, size and
   limit price (in BTC and USD), plus the spread's net cost, maximum gain
   and loss, and breakevens. It reminds you these are mainnet prices and
   testnet's may differ. Then it **waits for your go-ahead**.
5. It calls `venue_place_orders` once, with every leg. You get **one
   notification** that lists them all, with the estimated net cost or
   credit of the structure (fees included); **Details** shows each leg's
   full preview. One click on **Approve** covers exactly that list,
   nothing else, and anything short of it (reject, dismiss, timeout)
   sends none of them.
6. The legs are then sent one by one, in the order the AI gave. The venue
   has no all-or-nothing order, so if one is rejected (a wrong tick size,
   say) the AI stops by default, the rest are not sent, and it tells you
   which legs are live. It doesn't undo them on its own: cancelling is a
   new action, with its own approval.

### 7. Find structures for a market view

> *"I think BTC stays in a range for the next two weeks. What fits?"*
> (or the `find_opportunities` prompt with direction `neutral`, currency
> `BTC`, max_dte `14`)

`market_scan {"direction": "neutral", "currency": "BTC", "max_dte": 14}`
returns the scanner's ranking, by probability of profit unless you ask
otherwise. Each candidate comes with its strategy, expiry, strikes, net
credit or cost after the spread and fees, max profit, max loss,
reward/risk, probability of profit, its legs by instrument, and a `url`
that opens its strategy page set to exactly that expiry, strike and
width. A `scanner_url` opens the full ranking with the same filters. Pick
one and the AI can hand its legs straight to `paper_analyze`.

### 8. Signals on a position, and what to do about them

> *"Analyze my Deribit positions. Anything I should look at?"* (or the
> `review_account` prompt)

The AI reads `venue_get_positions` and passes them to `paper_analyze`
as legs with their fill prices, plus your collateral. It reports what
BOSS's paper trading reports: P&L if closed now, Greeks, max
profit/loss, breakevens, probability of profit, margin use, and the
**signals**, e.g. *"Tested leg: BTC-9OCT26-90000-P, with a delta of
-0.62 (above 0.35 in absolute value)."* Signals are facts that often
lead traders to adjust, never advice.

> *"What could I do about it?"*

`paper_suggest_adjustments` prices the alternatives against keeping the
position and closing it: closing or moving the tested leg, adding a
wing, turning it into another catalog strategy, a delta hedge with a
perpetual or future, or rolls to later expiries. Each one comes with its
trades, cost and the position it leaves. The efficient ones come first:
nothing else beats them on cost, max loss and probability of profit at
once. Nothing is traded. If you then want one, the AI places it with
`venue_place_orders`, one approval for the whole list.

Every paper answer carries a `url`. It opens that exact position in the
BOSS site's paper trading page, imported into your browser, with live
charts and the same Roll/Adjust panel.

### 9. "Show me"

> *"Show me that iron condor on Friday's expiry."*

`trumae_page_url {"page": "strategy", "slug": "short-iron-condor",
"exchange": "deribit", "currency": "BTC", "expiry": "2026-10-09",
"strike": 85000}` returns the strategy page set to that venue, expiry
and strike, in your language, e.g.
`https://trumae.tech/pt/strategy/short-iron-condor?currency=BTC&exchange=deribit&expiry=1791532800&strike=85000`.
The page shows the live payoff chart, Greeks and the cost to put it on.
The AI is told to offer links like this whenever a chart beats a
paragraph.

### 10. Pausing

Click **Pause AI** in the tray. For the next hour, or until you click it
again, every request answers:

```
{"code": "paused", "message": "the user has paused BOSSMCP's AI access until 2026-10-06T22:02:23-03:00; nothing was done. ..."}
```

That covers reads too. A well-behaved assistant stops and tells you.

### 11. Switch which account the AI uses

> *"Use my 'hedge' Deribit account from now on."*

`account_set_default {"venue": "deribit", "account_name": "hedge"}` asks
you first. The notification says whether that account is **testnet** or
**MAINNET — real money**. After you approve, every `venue_*` tool acts
through `hedge`.

## Safety model

- **Educational, with a disclaimer on every answer.** BOSSMCP is an
  educational tool, not investment advice. The AI is told to end every
  answer built on BOSSMCP's data with a disclaimer in your language: you
  are solely responsible for your decisions, and BOSS accepts no
  liability for losses or wrong decisions. The disclaimer links the
  site's [disclaimer page](https://trumae.tech/disclaimer). Every
  successful tool result also carries it as its last text, and every
  resource document ends with it, so the AI always has the exact wording
  at hand.
- **Consent is fail-closed.** Reject, dismiss, no answer before the timeout
  (30 s by default), or no way to ask: each of these means nothing is
  sent. Prompts come one at a time, and there is never an "approve all":
  a batch prompt shows its whole list of orders (at most 8) and its
  approval covers exactly that list.
  The consent window doesn't steal focus, and its Approve button ignores
  clicks during its first second.
- **Pause AI** in the tray cuts the AI off completely for an hour (or
  until you resume). Every tool, reads included, answers `paused`.
- **History…** in the tray shows every tool call: what was asked, with
  what parameters, and what you decided. It's `audit.log`, append-only.
  No BOSSMCP tool shows it to the AI. Each order sent carries the label
  `bossmcp<consent id>` (a batch's legs add `n1`, `n2`…), which matches
  its history entry.
- The AI talks to BOSSMCP over a Unix socket in a private directory, and
  the daemon checks with the kernel that every connection comes from your
  own user. BOSSMCP opens **no network port**.
- **What BOSSMCP cannot protect you from.** The gate covers what the AI
  does *through BOSSMCP*. An AI client that can also run commands on your
  computer (Claude Code, for example) runs them as you, and so can do what
  any program of yours can, such as asking the unlocked keychain for your
  API keys. BOSSMCP only accepts an approval that comes from the
  notification server itself, but it can't stop a program that already
  acts as you. Don't let an AI run commands unattended on the machine
  that holds your keys, and create venue keys **without withdrawal
  permission**.
- A preview's total assumes the best price on the book. When the limit
  allows worse ones, the prompt also shows the total if everything filled
  at the limit.
- Price previews ask the BOSS site only for the venue and instrument
  name, never the side, size or account. Testnet orders don't ask the
  site at all, because BOSS's market data is mainnet's.

## Files

Everything is in `~/.config/bossmcp/` (`$XDG_CONFIG_HOME/bossmcp/`), or
`~/Library/Application Support/bossmcp/` on macOS. The directory is 0700
and every file is 0600.

| File | Contents |
|---|---|
| `accounts.json` | Account names, venues, networks, defaults. **No credentials.** |
| `audit.log` | One JSON line per tool call |
| `prefs.json` | `lang`, `autostart`, `consent_timeout_seconds`, `pause_minutes` |

Credentials are stored in the keychain under service `bossmcp`, user
`<venue>/<account>` (on macOS, the login keychain; Keychain Access shows
them). The socket is `$XDG_RUNTIME_DIR/bossmcp/mcp.sock`; on macOS,
`mcp.sock` in the directory above.

## Flags

```
bossmcp [flags]               the daemon
  -lang en|es|pt              UI language and default content language (prefs: lang)
  -consent-timeout 30s        how long a prompt waits (prefs: consent_timeout_seconds)
  -site-url https://trumae.tech   BOSS site to read content and quotes from
  -socket PATH                socket path
  -log-level info

bossmcp bridge [-socket PATH] what an MCP client launches
bossmcp pass set|show|clear [-site-url URL]   the BOSS pass
```

A flag given on the command line overrides `prefs.json`.

## Troubleshooting

- **`site_unavailable`.** The BOSS site didn't answer, or the site you
  point at predates its `/api/v1`. Content tools need the site; account
  and order tools don't, except for price previews.
- **`pass_required`, `plan_required`, `pass_expired`, `pass_invalid`.**
  That tool needs a BOSS Pro + MCP pass (see [BOSS pass](#boss-pass)).
  **`quota_exceeded`:** today's free API quota is used up; it starts over
  at midnight UTC, or add a pass.
- **No tray icon on GNOME.** Install the AppIndicator extension. BOSSMCP
  keeps working without it.
- **Notifications have no buttons.** BOSSMCP falls back to its own
  approval window.
- **macOS: "socket path … longer than the … this OS allows".** A very
  long home directory path; start the daemon and the bridge with the same
  shorter `-socket`, e.g. `-socket /tmp/bossmcp-$USER/mcp.sock`.
- **`consent_unavailable`.** There is no notification server and no
  display (e.g. over SSH), so BOSSMCP has no way to ask you. It refuses
  rather than act unasked.

## Development

BOSSMCP reads the BOSS site only through its public API -- `/api/v2`
with the pass, or `/api/v1` on a site older than v2 (`internal/site`
switches by itself) -- whose types
and conventions live in [OptionsBoss/boss-api](https://github.com/OptionsBoss/boss-api).
A newer site may add fields; it never changes or removes them.

Gates (CI runs the same, see `.github/workflows/go.yml`):

```sh
CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 go vet ./... && test -z "$(gofmt -l .)"
CGO_ENABLED=0 go test ./... && go test -race ./...
```

Tests need no network and no site. `internal/fakesite` serves the site's
content endpoints from real answers recorded under
`internal/fakesite/testdata/content`, and the market, scanner and paper
endpoints from what each test programs. When a test asks for content that
isn't recorded yet, record it from a site running the current API:

```sh
BOSSMCP_FAKESITE_RECORD=https://trumae.tech go test ./...
```

The Linux tray and notification tests start a private `dbus-daemon`
(package `dbus` on Debian/Ubuntu) and skip without one. CI runs the tests
on Linux and macOS.

## License

[GNU AGPL-3.0](LICENSE). The API contract
([boss-api](https://github.com/OptionsBoss/boss-api)) is MIT.

> BOSSMCP is an educational tool. Nothing it or the AI shows is investment
> advice, and you alone are responsible for the orders you approve.
