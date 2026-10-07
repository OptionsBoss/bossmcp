package mcp

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// Resources (PROMPT.md §5.4) are the same content as the consultative
// tools, as markdown documents a client can attach or follow links
// between, read from the site's API on demand. Only templates are
// registered here; the concrete list comes from the site afterwards
// (PublishSiteResources), so the daemon's start never waits on it. The
// audit log is deliberately absent: PROMPT.md Q4 keeps it out of the AI's
// reach (the human reads it in BOSSMCP's own UI).

const markdownMIME = "text/markdown"

// resourceReader is the one read handler behind every resource, template
// or listed: it honors the pause switch and ends each document with the
// disclaimer, so no way of reading BOSSMCP's content skips either.
func resourceReader(src *site.Client, lang string, pause *Pause) sdk.ResourceHandler {
	disclaimer := disclaimerText(src, lang)
	return func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		if until, paused := pause.Until(); paused {
			return nil, pausedError(until)
		}
		res, err := readResource(ctx, src, req.Params.URI, lang)
		if err == nil {
			for _, c := range res.Contents {
				c.Text += "\n---\n\n" + disclaimer + "\n"
			}
		}
		return res, err
	}
}

func addResources(s *sdk.Server, src *site.Client, defLang string, pause *Pause) {
	read := resourceReader(src, defLang, pause)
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

// PublishSiteResources lists every strategy and article as a concrete
// resource, so a client's resource picker (Claude Desktop's attach menu,
// for one) shows them by name instead of only the URI templates. The list
// comes from the site, so this runs beside the server rather than in
// NewServer: the daemon starts at once, retries every interval while the
// site is unreachable, and the SDK tells connected clients the list
// changed once it lands.
func PublishSiteResources(ctx context.Context, s *sdk.Server, src *site.Client, lang string, pause *Pause, interval time.Duration) {
	for {
		err := publishSiteResources(ctx, s, src, lang, pause)
		if err == nil {
			return
		}
		slog.Info("resource list not published yet", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func publishSiteResources(ctx context.Context, s *sdk.Server, src *site.Client, lang string, pause *Pause) error {
	strategies, err := src.Strategies(ctx, lang)
	if err != nil {
		return err
	}
	articles, err := src.Articles(ctx, lang)
	if err != nil {
		return err
	}
	read := resourceReader(src, lang, pause)
	for _, st := range strategies {
		s.AddResource(&sdk.Resource{URI: "trumae://strategies/" + st.Slug, Name: st.Slug, Title: st.Name, MIMEType: markdownMIME}, read)
	}
	for _, a := range articles {
		s.AddResource(&sdk.Resource{URI: "trumae://articles/" + a.Key, Name: a.Key, Title: a.Title, Description: a.Definition, MIMEType: markdownMIME}, read)
	}
	return nil
}
