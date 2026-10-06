module github.com/trumae/goboss/bossmcp

go 1.25.0

require (
	github.com/godbus/dbus/v5 v5.2.2
	github.com/trumae/goboss v0.0.0
)

require golang.org/x/sys v0.30.0 // indirect

// bossmcp reuses the root module's packages (strategy data, i18n, pool,
// the embedded web assets) straight from this same checkout, never a
// published copy -- see CLAUDE.md's "bossmcp/ is a separate Go module".
replace github.com/trumae/goboss => ../
