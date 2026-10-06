package mcp

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"
)

// htmlToMarkdown converts a learn.Content.Body -- trusted HTML authored in
// internal/learn, limited to <h2>, <p>, <ul>/<li>, <strong>, <em>, <a> and
// <table> -- into markdown for an AI client. It is not a general HTML
// converter: an element outside that set contributes its text and nothing
// else, which is the right degradation for content the site's own authors
// control.
func htmlToMarkdown(body string) string {
	nodes, err := html.ParseFragment(strings.NewReader(body), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		return body
	}
	var b strings.Builder
	for _, n := range nodes {
		block(&b, n)
	}
	return strings.TrimSpace(b.String()) + "\n"
}

// htmlToMarkdownInline is htmlToMarkdown for a one-line fragment (a
// "common mistake" bullet), which may itself carry <strong> or a link.
func htmlToMarkdownInline(s string) string {
	nodes, err := html.ParseFragment(strings.NewReader(s), &html.Node{Type: html.ElementNode, Data: "p", DataAtom: atom.P})
	if err != nil {
		return s
	}
	var b strings.Builder
	for _, n := range nodes {
		inline(&b, n)
	}
	return strings.TrimSpace(collapse(b.String()))
}

func block(b *strings.Builder, n *html.Node) {
	if n.Type == html.TextNode {
		if t := strings.TrimSpace(collapse(n.Data)); t != "" {
			b.WriteString(t + "\n\n")
		}
		return
	}
	if n.Type != html.ElementNode {
		return
	}
	switch n.DataAtom {
	case atom.H2, atom.H3:
		prefix := "## "
		if n.DataAtom == atom.H3 {
			prefix = "### "
		}
		b.WriteString(prefix + inlineText(n) + "\n\n")
	case atom.P:
		b.WriteString(inlineText(n) + "\n\n")
	case atom.Ul, atom.Ol:
		i := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.DataAtom != atom.Li {
				continue
			}
			i++
			marker := "- "
			if n.DataAtom == atom.Ol {
				marker = strconv.Itoa(i) + ". "
			}
			b.WriteString(marker + inlineText(c) + "\n")
		}
		b.WriteString("\n")
	case atom.Table:
		table(b, n)
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			block(b, c)
		}
	}
}

func table(b *strings.Builder, n *html.Node) {
	var rows [][]string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.DataAtom == atom.Tr {
			var cells []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom == atom.Td || c.DataAtom == atom.Th {
					cells = append(cells, strings.ReplaceAll(inlineText(c), "|", `\|`))
				}
			}
			rows = append(rows, cells)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	if len(rows) == 0 {
		return
	}
	// Markdown tables need a header row; the first row is the <thead> one
	// in every table internal/learn writes.
	for i, r := range rows {
		b.WriteString("| " + strings.Join(r, " | ") + " |\n")
		if i == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", len(r)) + "\n")
		}
	}
	b.WriteString("\n")
}

func inlineText(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inline(&b, c)
	}
	return strings.TrimSpace(collapse(b.String()))
}

func inline(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
		return
	case html.ElementNode:
	default:
		return
	}
	switch n.DataAtom {
	case atom.Strong, atom.B:
		b.WriteString("**" + inlineText(n) + "**")
	case atom.Em, atom.I:
		b.WriteString("*" + inlineText(n) + "*")
	case atom.Br:
		b.WriteString(" ")
	case atom.A:
		text := inlineText(n)
		if uri, ok := rewriteHref(attr(n, "href")); ok {
			b.WriteString("[" + text + "](" + uri + ")")
		} else {
			b.WriteString(text)
		}
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			inline(b, c)
		}
	}
}

// rewriteHref maps a site path in article copy to the BOSSMCP resource
// for the same content. Anything with no resource equivalent (/scanner,
// /dashboard, ... -- live pages, not content) or pointing at an
// unreviewed article keeps its text and loses the link, rather than
// handing the AI a path it can't resolve.
func rewriteHref(href string) (string, bool) {
	path, _, _ := strings.Cut(href, "#")
	if slug, ok := strings.CutPrefix(path, "/strategy/"); ok {
		if _, found := strategy.BySlug(slug); found {
			return strategyURI(slug), true
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(path, "/learn/"); ok {
		if group, slug, cut := strings.Cut(rest, "/"); cut {
			if a, found := learn.Find(group, slug); found && a.Reviewed {
				return articleURI(a), true
			}
		}
	}
	return "", false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }
