module github.com/trumae/goboss/bossmcp

go 1.27.1

require (
	github.com/crgimenes/glaze v0.0.76
	github.com/esiqveland/notify v0.14.0
	github.com/godbus/dbus/v5 v5.2.2
	github.com/google/jsonschema-go v0.4.3
	github.com/modelcontextprotocol/go-sdk v1.6.0
	github.com/trumae/goboss v0.0.0
	github.com/zalando/go-keyring v0.2.8
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/redis/go-redis/v9 v9.22.0 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	go.uber.org/atomic v1.11.0 // indirect
	golang.org/x/image v0.41.0 // indirect
	golang.org/x/net v0.59.0 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)

// bossmcp reuses the root module's packages (strategy data, i18n, pool,
// the embedded web assets) straight from this same checkout, never a
// published copy -- see CLAUDE.md's "bossmcp/ is a separate Go module".
replace github.com/trumae/goboss => ../
