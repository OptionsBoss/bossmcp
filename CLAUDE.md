# CLAUDE.md

BOSSMCP is a desktop MCP gatekeeper: an AI client launches `bossmcp
bridge`, which relays MCP over a Unix socket to the daemon (`bossmcp`),
which owns the venue credentials, asks the user before any order action,
and reads everything about options from the BOSS site (trumae.tech) over
its public API. `PROMPT.md` is the original plan (historical: it predates
the move out of the site's repository; where it disagrees with this file,
this file wins).

## Gates

Run before every commit (CI runs the same, `.github/workflows/go.yml`):

```sh
CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 go vet ./... && test -z "$(gofmt -l .)"
CGO_ENABLED=0 go test ./... && go test -race ./...
for t in linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64; do GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build -o /dev/null ./cmd/bossmcp; done
```

## Invariants

- **Pure Go, always `CGO_ENABLED=0`.** No `import "C"`, no dependency
  that needs one. WebKit is loaded at run time (crgimenes/glaze), D-Bus is
  godbus, the macOS menu bar is crgimenes/native/tray (AppKit via purego),
  the keychain is zalando/go-keyring. Every target in the loop
  above must keep compiling.
- **The site is reached only through its public API** -- `/api/v2`,
  carrying the user's BOSS pass, or `/api/v1` when the site predates v2
  (`internal/site` falls back once and stays there). The contract
  (paths, JSON types, conventions) is
  [github.com/OptionsBoss/boss-api](https://github.com/OptionsBoss/boss-api),
  imported as `api`. Never vendor or copy site code, never read Redis,
  never compile content in: `go list -deps ./cmd/bossmcp` must contain
  neither `OptionsBoss/goboss` nor a Redis client (CI enforces). A field
  you need that the API lacks is a change to boss-api first (add, tag,
  `go get github.com/OptionsBoss/boss-api@vX.Y.Z`); the site only adds
  fields, so code must tolerate older sites missing new ones.
- **The BOSS pass is a credential too**: keychain only
  (`secrets.SetPass`), sent only as the site's `Authorization` header,
  never in a tool result, log or audit line. New orders need a valid Pro
  + MCP pass (`mcp.Membership`, judged by the site's `/api/v2/pass`);
  cancelling and amending never do -- nobody gets stuck in a position
  because a pass ran out. Don't gate those.
- **Credentials live only in the OS keychain** (`internal/secrets`). Never
  in files, flags, environment, logs, audit lines, tool output, errors or
  tests' golden data. The AI never sees a secret; it names an account as
  `<venue>/<account>`.
- **Every state-changing tool goes through the consent gate**
  (`internal/mcp/consent.go`): a native notification with a preview, one
  at a time, fail-closed. Timeout, dismissal, no notifier and no display
  all mean "no" (`consent_timeout`, `consent_denied`,
  `consent_unavailable`). There is no "approve all" and no
  auto-approval; don't add one. Pause (tray) refuses every tool.
  The batch tools (`venue_place_orders`, `venue_cancel_orders`,
  `venue_amend_orders`, `internal/mcp/tools_batch.go`) are not an
  exception: one prompt shows a *closed list* of at most `MaxBatch`
  actions in full, and one Approve covers exactly that list. Nothing can
  be added to an approval, no approval outlives its call, and anything
  short of Approve sends none of them. After approval the actions go out
  one by one in the order given (no venue has an atomic batch), each
  result is reported, and a failure is never undone automatically.
- **Orders: limit only, options only** (`venue.IsOption`; cancelling
  works on any order), on the default account's own network, testnet or
  mainnet -- the prompt always says which. Amending keeps the order's
  post-only unless the call sets it. A request the venue never answered
  is `outcome_unknown` (`venue.UncertainError`), never a plain failure:
  it may have been carried out. All three venues trade
  (`internal/venue/{deribit,okx_trade,bybit_trade}.go`). An order's amount
  is the underlying coin everywhere (the OKX adapter converts its
  contracts); a venue rule knowable before asking is checked before
  consent (`venue.CheckOrder`, `AmendsPostOnly`, the `Prechecker` a
  client may implement). Labels are `venue.OrderLabel`: alphanumeric,
  at most 32 (OKX's clOrdId). History (`venue_get_trades`,
  `venue_get_settlements`, `internal/venue/history.go`) is a separate,
  read-only `History` reader. Fees are normalized to positive = paid.
- **Every tool call is audited** (`internal/mcp/audit.go`, JSONL), with
  arguments but never secrets. Register tools with `addTool`, which also
  audits, honours pause and appends the disclaimer.
- **Every answer built from BOSSMCP data carries the educational
  disclaimer** (`withDisclaimer`, and the rule in the server
  instructions). Don't remove it from a tool or a prompt.
- **The socket is the user's only.** The daemon checks the peer's UID
  (`SO_PEERCRED` on Linux, `LOCAL_PEERCRED` on macOS,
  `internal/mcp/peercred_*.go`) and the socket lives in
  `$XDG_RUNTIME_DIR/bossmcp` (macOS: the config dir), mode 0700.
- **macOS: AppKit owns the main thread.** There the tray's run loop runs
  on the main goroutine and `ui.Loop` on another, started from the
  tray's `OnReady`; the tray stops only after the windows loop returned
  (`runUI` in `cmd/bossmcp/main.go`). Consent uses the BOSSMCP window
  (`notify.New` is `ErrUnsupported` there).
- **UI text lives in `internal/text`**: every key in en, es and pt, with
  the same %-verbs (its test enforces both).
- **Tool schemas tell the agent the rules.** Enums and bounds go in the
  input schema (`schemaFor` in `internal/mcp/schema.go`); every error code
  a tool can return is explained in the server instructions (a test
  enforces it). New tools need both.

## Tests

No test touches the network, a real site, a real keychain, the user's
D-Bus session or a real venue.

- `internal/fakesite` is the site: content endpoints answer from real
  responses recorded in `internal/fakesite/testdata/content`; markets,
  quotes, scanner and paper endpoints answer from what the test programs
  (`fs.Quotes`, `fs.Scan`, `fs.Analysis`, `fs.Adjust`) and record what was
  asked (`fs.Requests`). The site's own math is tested in the site's
  repository; here, test the plumbing. To record new content:
  `BOSSMCP_FAKESITE_RECORD=https://trumae.tech go test ./...`, then review
  the new files before committing.
- `internal/testbus` starts a private `dbus-daemon` for tray and
  notification tests; they skip without one.
- Venue tests use `httptest` fakes of the venue API; never real keys.

Placing a real (testnet) order, or anything else that reaches a venue,
needs the user's go-ahead each time.
