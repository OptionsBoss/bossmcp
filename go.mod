module github.com/trumae/goboss/bossmcp

go 1.26.0

require (
	github.com/godbus/dbus/v5 v5.2.2
	github.com/modelcontextprotocol/go-sdk v1.6.0
	github.com/trumae/goboss v0.0.0
	golang.org/x/net v0.59.0
)

require (
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)

// bossmcp reuses the root module's packages (strategy data, i18n, pool,
// the embedded web assets) straight from this same checkout, never a
// published copy -- see CLAUDE.md's "bossmcp/ is a separate Go module".
replace github.com/trumae/goboss => ../
