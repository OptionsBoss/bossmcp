package text

import (
	"regexp"
	"slices"
	"testing"
)

var verb = regexp.MustCompile(`%[a-z]`)

// Every key exists in every catalog with the same %-verbs in the same
// order, so a translation can't silently drop or swap an argument.
func TestCatalogsMatch(t *testing.T) {
	for _, lang := range Langs {
		cat := catalogs[lang]
		if len(cat) != len(en) {
			t.Errorf("%s has %d keys, en %d", lang, len(cat), len(en))
		}
		for k, v := range en {
			tr, ok := cat[k]
			if !ok {
				t.Errorf("%s is missing %q", lang, k)
				continue
			}
			if !slices.Equal(verb.FindAllString(v, -1), verb.FindAllString(tr, -1)) {
				t.Errorf("%s %q: verbs %v vs en %v", lang, k, verb.FindAllString(tr, -1), verb.FindAllString(v, -1))
			}
		}
	}
}

func TestFallback(t *testing.T) {
	if T("pt", "tray.quit") != "Sair" || T("fr", "tray.quit") != "Quit" || T("pt", "no.such.key") != "no.such.key" {
		t.Fatal("fallback chain broken")
	}
}
