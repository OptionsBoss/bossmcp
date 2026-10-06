package mcp

import (
	"regexp"
	"strings"
	"testing"

	"github.com/trumae/goboss/internal/i18n"
	"github.com/trumae/goboss/internal/learn"
)

func TestHTMLToMarkdown(t *testing.T) {
	in := `<h2>Reading it</h2>
<p>A <strong>long call</strong> is in <a href="/strategy/long-call">this page</a>; see the
<a href="/scanner">scanner</a> and <a href="/learn/greeks/delta#x">delta</a>.</p>
<ul><li>one</li><li><em>two</em></li></ul>
<table><thead><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td>1</td><td>x | y</td></tr></tbody></table>`
	want := `## Reading it

A **long call** is in [this page](trumae://strategies/long-call); see the scanner and [delta](trumae://articles/greeks/delta).

- one
- *two*

| A | B |
| --- | --- |
| 1 | x \| y |
`
	if got := htmlToMarkdown(in); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Guards the converter against the real corpus rather than a fixture:
// any tag internal/learn starts using that htmlToMarkdown doesn't know
// would otherwise leak into what the AI reads.
func TestEveryArticleConvertsWithoutLeftoverHTML(t *testing.T) {
	tag := regexp.MustCompile(`<\/?[a-zA-Z][^>]*>`)
	for _, lang := range i18n.All {
		for _, a := range learn.Articles {
			md := articleMarkdown(a, lang)
			if m := tag.FindString(md); m != "" {
				t.Errorf("%s %s: leftover HTML %q", lang, articleKey(a), m)
			}
			if strings.Contains(md, "](/") {
				t.Errorf("%s %s: unrewritten site link", lang, articleKey(a))
			}
		}
	}
}
