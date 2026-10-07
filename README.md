# BOSSMCP

BOSSMCP is a small desktop daemon that sits between an AI assistant
(Claude Desktop, Claude Code or any MCP client) and your crypto-options
venue accounts. It gives the AI two things:

- **Knowledge:** BOSS's options strategies, knowledge-base articles and
  glossary, read live from [trumae.tech](https://trumae.tech)'s API.
- **Hands, with a leash:** read your positions, balances and open orders,
  and place, change or cancel limit orders. **Every action that changes
  something waits for you to click "Approve" on a desktop notification**,
  showing a preview first. Without that click, nothing happens.

Your API keys never leave your machine. They live in the system keychain
and never reach the AI, the logs or the network, except in the signed
request to your own venue.

> v0.1: Linux only. Orders go to **Deribit testnet** accounts only.
> Reads work on mainnet accounts too. OKX and Bybit trading come later.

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

The binary is pure Go (no cgo) and statically linked. It loads the system
WebKit at run time and bundles none.

## Install

Download `bossmcp-linux-amd64` (or `-arm64`) from the
[releases](../../releases?q=bossmcp) page, check it against
`SHA256SUMS`, then:

```sh
install -m 755 bossmcp-linux-amd64 ~/.local/bin/bossmcp
bossmcp &
```

Or build from source, which needs Go and no C compiler:

```sh
make bossmcp          # -> bin/bossmcp
```

On its first run, BOSSMCP:

- opens the **Accounts** window, so you can add a venue account (see
  below);
- registers itself to **start at login**. Turn that off from the tray
  ("Start at login").

## Connect your AI

The AI client starts `bossmcp bridge`, which relays to the running daemon.

**Claude Code:**

```sh
claude mcp add bossmcp -- ~/.local/bin/bossmcp bridge
```

**Claude Desktop** (`~/.config/Claude/claude_desktop_config.json`):

```json
{
  "mcpServers": {
    "bossmcp": { "command": "/home/you/.local/bin/bossmcp", "args": ["bridge"] }
  }
}
```

The daemon must be running, from the tray or autostart. If it isn't,
`bridge` exits with a clear error and the client shows the server as
failed.

## Add an account

Tray → **Accounts…** → choose the venue, give the account a name, choose
**Testnet** or **Mainnet** (there is no default), and paste the API key
and secret. OKX also needs its passphrase.

- Create the key with **read and trade permissions only. Never enable
  withdrawals.** For Deribit testnet: test.deribit.com → Account → API,
  scopes `trade:read_write` and `account:read`.
- The first account on a venue becomes its **default**. The AI only sees
  and uses each venue's default account, by name and network, never its
  credential.

## What the AI can do

| Tool | What it does | Asks you first? |
|---|---|---|
| `trumae_list_strategies`, `trumae_get_strategy`, `trumae_search`, `trumae_get_concept`, `trumae_list_articles`, `trumae_get_glossary` | BOSS content, in en/es/pt | No |
| `account_list_accounts` | Your default account per venue | No |
| `account_set_default` | Switch a venue's default account | **Yes** |
| `venue_get_positions`, `venue_get_balances`, `venue_list_orders` | Read the default account | No |
| `venue_place_order`, `venue_amend_order` | Limit orders only, with a preview and a "Details" button | **Yes** |
| `venue_cancel_order` | Cancel an open order | **Yes** |

Content is also available as `trumae://strategies/{slug}`,
`trumae://articles/{group}/{slug}`, `trumae://concepts/{key}` and
`trumae://glossary/{term}` resources.

Order sizes and prices are in **the venue's own units**. On Deribit, an
option's amount is in the coin (`0.1` = 0.1 BTC) and its price is in coin
per coin (`0.0125`), not USD.

## Safety model

- **Consent is fail-closed.** Reject, dismiss, no answer before the timeout
  (30 s by default), or no way to ask: each of these means nothing is
  sent. Prompts come one at a time, and there is never an "approve all".
  The consent window doesn't steal focus, and its Approve button ignores
  clicks during its first second.
- **Pause AI** in the tray cuts the AI off completely for an hour (or
  until you resume). Every tool, reads included, answers `paused`.
- **History…** in the tray shows every tool call: what was asked, with
  what parameters, and what you decided. It's `audit.log`, append-only.
  The AI cannot read it. Each order sent carries the label
  `bossmcp-<consent id>`, which matches its history entry.
- The AI talks to BOSSMCP over a Unix socket in a private directory, and
  the daemon checks with the kernel that every connection comes from your
  own user. BOSSMCP opens **no network port**.
- Price previews ask the BOSS site only for the venue and instrument
  name, never the side, size or account. Testnet orders don't ask the
  site at all, because BOSS's market data is mainnet's.

## Files

Everything is in `~/.config/bossmcp/` (`$XDG_CONFIG_HOME/bossmcp/`). The
directory is 0700 and every file is 0600.

| File | Contents |
|---|---|
| `accounts.json` | Account names, venues, networks, defaults. **No credentials.** |
| `audit.log` | One JSON line per tool call |
| `prefs.json` | `lang`, `autostart`, `consent_timeout_seconds`, `pause_minutes` |

Credentials are stored in the keychain under service `bossmcp`, user
`<venue>/<account>`. The socket is `$XDG_RUNTIME_DIR/bossmcp/mcp.sock`.

## Flags

```
bossmcp [flags]               the daemon
  -lang en|es|pt              UI language and default content language (prefs: lang)
  -consent-timeout 30s        how long a prompt waits (prefs: consent_timeout_seconds)
  -site-url https://trumae.tech   BOSS site to read content and quotes from
  -allow-mainnet-orders       let order tools act on mainnet accounts (off in v0.1)
  -socket PATH                socket path
  -log-level info

bossmcp bridge [-socket PATH] what an MCP client launches
```

A flag given on the command line overrides `prefs.json`.

## Troubleshooting

- **`site_unavailable`.** The BOSS site didn't answer, or the site you
  point at predates its `/api/v1`. Content tools need the site; account
  and order tools don't, except for price previews.
- **No tray icon on GNOME.** Install the AppIndicator extension. BOSSMCP
  keeps working without it.
- **Notifications have no buttons.** BOSSMCP falls back to its own
  approval window.
- **`consent_unavailable`.** There is no notification server and no
  display (e.g. over SSH), so BOSSMCP has no way to ask you. It refuses
  rather than act unasked.
