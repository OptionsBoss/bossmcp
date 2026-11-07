module github.com/OptionsBoss/bossmcp

go 1.27.1

require (
	github.com/OptionsBoss/boss-api v0.2.0
	github.com/crgimenes/glaze v0.0.76
	github.com/crgimenes/native v0.1.16
	github.com/esiqveland/notify v0.14.0
	github.com/godbus/dbus/v5 v5.2.2
	github.com/google/jsonschema-go v0.4.3
	github.com/modelcontextprotocol/go-sdk v1.6.0
	github.com/zalando/go-keyring v0.2.8
	golang.org/x/sys v0.48.0
)

require (
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/tools v0.49.0 // indirect
)

replace github.com/OptionsBoss/boss-api => ../boss-api
