// Package text is BOSSMCP's own UI text -- tray menu, consent prompts,
// the accounts and history windows -- in en/es/pt. It is deliberately not
// the root module's internal/i18n: that catalog is the site's chrome and
// would drag the site's tables into a binary that reads all site content
// over the API (PROMPT.md §0). What the AI reads (tool descriptions,
// error messages) stays English; this is only what the person sees.
package text

import "fmt"

// Langs are the supported UI languages, matching the site's.
var Langs = []string{"en", "es", "pt"}

var catalogs = map[string]map[string]string{"en": en, "es": es, "pt": pt}

// T is key in lang, falling back to English and then to the key itself,
// so a missing translation shows up rather than rendering empty.
func T(lang, key string) string {
	if s, ok := catalogs[lang][key]; ok {
		return s
	}
	if s, ok := en[key]; ok {
		return s
	}
	return key
}

// F is T used as a format string.
func F(lang, key string, args ...any) string { return fmt.Sprintf(T(lang, key), args...) }

// Map is lang's whole catalog, for pages whose scripts build text at run
// time (the accounts and history windows).
func Map(lang string) map[string]string {
	out := make(map[string]string, len(en))
	for k := range en {
		out[k] = T(lang, k)
	}
	return out
}
