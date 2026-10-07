package mcp

import (
	"context"
	"net/url"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// Resources (PROMPT.md §5.4) are the same content as the consultative
// tools, as markdown documents a client can attach or follow links
// between, read from the site's API on demand. Only templates are
// registered -- a fixed list of concrete resources would have to be
// fetched at startup, tying the daemon's start to the site being up. The
// audit log is deliberately absent: PROMPT.md Q4 keeps it out of the AI's
// reach (the human reads it in BOSSMCP's own UI).

const markdownMIME = "text/markdown"

func addResources(s *sdk.Server, src *site.Client, defLang string, pause *Pause) {
	read := func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		if until, paused := pause.Until(); paused {
			return nil, pausedError(until)
		}
		return readResource(ctx, src, req.Params.URI, defLang)
	}
	for _, t := range []sdk.ResourceTemplate{
		{Name: "strategy", URITemplate: "trumae://strategies/{slug}{?lang}", Description: "An option strategy's full reference text."},
		{Name: "article", URITemplate: "trumae://articles/{group}/{slug}{?lang}", Description: "A knowledge-base article."},
		{Name: "concept", URITemplate: "trumae://concepts/{key}{?lang}", Description: "The knowledge-base article explaining a concept key."},
		{Name: "glossary", URITemplate: "trumae://glossary/{term}{?lang}", Description: "A glossary term's definition."},
	} {
		t.MIMEType = markdownMIME
		s.AddResourceTemplate(&t, read)
	}
}

func readResource(ctx context.Context, src *site.Client, uri string, defLang string) (*sdk.ReadResourceResult, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "trumae" {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	lang, err := resolveLang(u.Query().Get("lang"), defLang)
	if err != nil {
		return nil, err
	}
	path := strings.Trim(u.Path, "/")

	var md string
	switch u.Host {
	case "strategies":
		st, err := src.Strategy(ctx, path, lang)
		if err != nil {
			return nil, resourceErr(uri, err)
		}
		md = st.Markdown
	case "articles", "concepts":
		a, err := src.Article(ctx, path, lang)
		if err != nil {
			return nil, resourceErr(uri, err)
		}
		md = a.Markdown
	case "glossary":
		g, err := src.Glossary(ctx, path, lang)
		if err != nil {
			return nil, resourceErr(uri, err)
		}
		md = g.Markdown
	default:
		return nil, sdk.ResourceNotFoundError(uri)
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: markdownMIME, Text: toURIs(md)}}}, nil
}

func resourceErr(uri string, err error) error {
	if site.IsNotFound(err) {
		return sdk.ResourceNotFoundError(uri)
	}
	return siteErr(err)
}
