package main

import (
	"testing"
	"time"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
)

// A flag given explicitly beats prefs.json, which beats the default.
func TestPrefsPrecedence(t *testing.T) {
	p := secrets.Prefs{Lang: "pt", ConsentTimeoutSeconds: 45}

	o := daemonOpts{lang: "en", consentTimeout: 30 * time.Second, explicit: map[string]bool{}}
	o.applyPrefs(p)
	if o.lang != "pt" || o.consentTimeout != 45*time.Second {
		t.Fatalf("prefs not applied: %+v", o)
	}

	o = daemonOpts{lang: "es", consentTimeout: 10 * time.Second, explicit: map[string]bool{"lang": true, "consent-timeout": true}}
	o.applyPrefs(p)
	if o.lang != "es" || o.consentTimeout != 10*time.Second {
		t.Fatalf("explicit flags overridden: %+v", o)
	}

	o = daemonOpts{lang: "en", explicit: map[string]bool{}}
	o.applyPrefs(secrets.Prefs{Lang: "fr"})
	if o.lang != "en" {
		t.Fatalf("invalid prefs lang accepted: %q", o.lang)
	}
}
