package mcp

import (
	"context"
	"net/url"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/i18n"
	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"
)

// Resources (PROMPT.md §5.4) are the same content as the consultative
// tools, as markdown documents a client can attach or follow links
// between. The audit log is deliberately absent: PROMPT.md Q4 keeps it
// out of the AI's reach (the human reads it in BOSSMCP's own UI).

const markdownMIME = "text/markdown"

func addResources(s *sdk.Server, defLang i18n.Lang) {
	read := func(_ context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		return readResource(req.Params.URI, defLang)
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

	// Concrete entries too, so a client's resource picker can list them
	// without the AI having to call a tool first; they're in the daemon's
	// default language, any other one is a ?lang= away.
	for _, info := range strategy.Strategies {
		info = strategy.Localized(info, string(defLang))
		s.AddResource(&sdk.Resource{URI: strategyURI(info.Slug), Name: info.Slug, Title: info.Name, MIMEType: markdownMIME}, read)
	}
	for _, a := range learn.Articles {
		if a.Reviewed {
			s.AddResource(&sdk.Resource{URI: articleURI(a), Name: articleKey(a), Title: learn.Localized(a, string(defLang)).Title, MIMEType: markdownMIME}, read)
		}
	}
}

func readResource(uri string, defLang i18n.Lang) (*sdk.ReadResourceResult, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "trumae" {
		return nil, sdk.ResourceNotFoundError(uri)
	}
	lang, err := resolveLang(u.Query().Get("lang"), defLang)
	if err != nil {
		return nil, err
	}
	path := strings.Trim(u.Path, "/")

	var text string
	switch u.Host {
	case "strategies":
		info, err := lookupStrategy(path, lang)
		if err != nil {
			return nil, sdk.ResourceNotFoundError(uri)
		}
		text = strategyMarkdown(info, lang)
	case "articles", "concepts":
		// lookupArticle already accepts both a concept key and a
		// group/slug, and refuses unreviewed articles.
		a, err := lookupArticle(path)
		if err != nil {
			return nil, sdk.ResourceNotFoundError(uri)
		}
		text = articleMarkdown(a, lang)
	case "glossary":
		i, e, err := lookupGlossary(path, lang)
		if err != nil {
			return nil, sdk.ResourceNotFoundError(uri)
		}
		text = glossaryMarkdown(i, e, lang)
	default:
		return nil, sdk.ResourceNotFoundError(uri)
	}
	return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: uri, MIMEType: markdownMIME, Text: text}}}, nil
}
