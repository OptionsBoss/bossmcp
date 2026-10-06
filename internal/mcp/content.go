package mcp

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/trumae/goboss/internal/i18n"
	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"
)

// Everything here is a read-only view over the root module's content
// tables -- strategy.Strategies, learn.Articles, i18n.Glossary -- and
// their existing localization (strategy.Localized, learn.Localized,
// i18n.T). None of it is copied: a fix to a strategy's text on the site
// is the same fix here.

func resolveLang(arg string, def i18n.Lang) (i18n.Lang, error) {
	if arg == "" {
		return def, nil
	}
	l, ok := i18n.Parse(arg)
	if !ok {
		return "", invalidArgument("unsupported lang %q: use en, es or pt", arg)
	}
	return l, nil
}

func lookupStrategy(slug string, lang i18n.Lang) (strategy.StrategyInfo, error) {
	info, ok := strategy.BySlug(slug)
	if !ok {
		return strategy.StrategyInfo{}, notFound("no strategy %q; trumae_list_strategies lists every slug", slug)
	}
	return strategy.Localized(info, string(lang)), nil
}

// lookupArticle accepts either a concept key ("implied-volatility") or an
// article key ("options/implied-volatility"), since trumae_list_articles
// hands out the latter and the site's own "?" links speak the former.
// An unreviewed article doesn't exist as far as BOSSMCP is concerned --
// CLAUDE.md: none is published unreviewed, and there is no -learn-drafts
// equivalent here.
func lookupArticle(key string) (learn.Article, error) {
	a, ok := learn.ConceptArticle(key)
	if !ok {
		if group, slug, cut := strings.Cut(key, "/"); cut {
			a, ok = learn.Find(group, slug)
		}
	}
	if !ok || !a.Reviewed {
		return learn.Article{}, notFound("no article for %q; trumae_list_articles lists every key", key)
	}
	return a, nil
}

// lookupGlossary matches term against lang's glossary case- and
// diacritic-insensitively, as a whole term first and then as a substring
// that has to be unambiguous. A concept key ("implied-volatility") is
// accepted too, since that's what trumae://glossary URIs use.
func lookupGlossary(term string, lang i18n.Lang) (int, i18n.GlossaryEntry, error) {
	entries := i18n.Glossary(lang)
	for i, c := range learn.GlossaryConcepts {
		if c == term && i < len(entries) {
			return i, entries[i], nil
		}
	}
	needle := strategy.FoldText(strings.TrimSpace(term))
	if needle == "" {
		return 0, i18n.GlossaryEntry{}, invalidArgument("empty glossary term")
	}
	var partial []int
	for i, e := range entries {
		folded := strategy.FoldText(e.Term)
		if folded == needle {
			return i, e, nil
		}
		if strings.Contains(folded, needle) {
			partial = append(partial, i)
		}
	}
	switch len(partial) {
	case 1:
		return partial[0], entries[partial[0]], nil
	case 0:
		return 0, i18n.GlossaryEntry{}, notFound("no glossary term matches %q", term)
	default:
		names := make([]string, len(partial))
		for k, i := range partial {
			names[k] = entries[i].Term
		}
		return 0, i18n.GlossaryEntry{}, invalidArgument("%q is ambiguous: %s", term, strings.Join(names, ", "))
	}
}

// glossaryConcept is the published article behind glossary entry i, if
// any (learn.GlossaryConcepts is index-aligned with i18n.Glossary).
func glossaryConcept(i int) (string, learn.Article, bool) {
	if i >= len(learn.GlossaryConcepts) {
		return "", learn.Article{}, false
	}
	key := learn.GlossaryConcepts[i]
	a, err := lookupArticle(key)
	return key, a, err == nil
}

func articleKey(a learn.Article) string { return a.Group + "/" + a.Slug }

// Resource URIs. Content links are rewritten to these (see htmlToMarkdown)
// so the AI can follow one with a resources/read instead of being handed a
// site path that, without BOSS's domain (CLAUDE.md: never hardcoded),
// leads nowhere.
func strategyURI(slug string) string    { return "trumae://strategies/" + slug }
func articleURI(a learn.Article) string { return "trumae://articles/" + articleKey(a) }
func glossaryURI(key string) string     { return "trumae://glossary/" + url.PathEscape(key) }

func label(lang i18n.Lang, key string) string { return i18n.T(lang, key) }

func enum(lang i18n.Lang, v fmt.Stringer) string { return i18n.T(lang, "enum."+v.String()) }

func strikeOffset(n int) string {
	if n == 0 {
		return "ATM"
	}
	return fmt.Sprintf("ATM%+d", n)
}

func legLine(l strategy.LegTemplate, lang i18n.Lang) string {
	s := fmt.Sprintf("%s %d× %s — %s %s", enum(lang, l.Position), l.Ratio, enum(lang, l.Right),
		label(lang, "panel.strike"), strikeOffset(l.StrikeOffset))
	if l.FarExpiry {
		s += " (" + label(lang, "panel.farExpiry") + ")"
	}
	return s
}

func strategyMarkdown(info strategy.StrategyInfo, lang i18n.Lang) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", info.Name)
	for _, d := range []struct {
		key string
		v   fmt.Stringer
	}{
		{"dim.proficiency", info.Proficiency}, {"dim.direction", info.Direction},
		{"dim.volatility", info.Volatility}, {"dim.risk", info.Risk},
		{"dim.reward", info.Reward}, {"dim.type", info.Type},
	} {
		fmt.Fprintf(&b, "- **%s:** %s\n", label(lang, d.key), enum(lang, d.v))
	}
	section := func(key, text string) {
		if text != "" {
			fmt.Fprintf(&b, "\n## %s\n\n%s\n", label(lang, key), text)
		}
	}
	list := func(key string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n\n", label(lang, key))
		for _, it := range items {
			fmt.Fprintf(&b, "- %s\n", it)
		}
	}
	section("strategy.description", info.Description)
	list("strategy.setup", info.Setup)
	legs := make([]string, len(info.Legs))
	for i, l := range info.Legs {
		legs[i] = legLine(l, lang)
	}
	list("strategy.legs", legs)
	section("strategy.context", info.Context)
	section("strategy.riskProfile", info.RiskProfileText)
	list("strategy.pros", info.Pros)
	list("strategy.cons", info.Cons)
	section("strategy.timeEffect", info.TimeEffect)
	section("strategy.volatilityEffect", info.VolatilityEffect)
	var looks []string
	for _, slug := range info.LookAlikes {
		if other, err := lookupStrategy(slug, lang); err == nil {
			looks = append(looks, fmt.Sprintf("[%s](%s)", other.Name, strategyURI(slug)))
		}
	}
	list("strategy.lookAlikes", looks)
	return b.String()
}

func articleMarkdown(a learn.Article, lang i18n.Lang) string {
	c := learn.Localized(a, string(lang))
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n*%s*\n\n%s", c.Title, c.Definition, htmlToMarkdown(c.Body))
	if len(c.Mistakes) > 0 {
		fmt.Fprintf(&b, "\n## %s\n\n", label(lang, "learn.mistakes"))
		for _, m := range c.Mistakes {
			fmt.Fprintf(&b, "- %s\n", htmlToMarkdownInline(m))
		}
	}
	if len(a.Strategies) > 0 {
		fmt.Fprintf(&b, "\n## %s\n\n", label(lang, "learn.whereInBoss"))
		for _, slug := range a.Strategies {
			if info, err := lookupStrategy(slug, lang); err == nil {
				fmt.Fprintf(&b, "- [%s](%s)\n", info.Name, strategyURI(slug))
			}
		}
	}
	return b.String()
}

func glossaryMarkdown(i int, e i18n.GlossaryEntry, lang i18n.Lang) string {
	s := fmt.Sprintf("# %s\n\n%s\n", e.Term, e.Definition)
	if _, a, ok := glossaryConcept(i); ok {
		s += fmt.Sprintf("\n[%s](%s)\n", learn.Localized(a, string(lang)).Title, articleURI(a))
	}
	return s
}

// snippet cuts s to about n runes at a word boundary.
func snippet(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndexByte(cut, ' '); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.") + "…"
}
