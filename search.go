package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"golang.org/x/net/html"
)

// bingSearchConfig configures the web search tool. Endpoint and Client are
// overridable so tests can serve a fixture; the zero value uses Bing.
type bingSearchConfig struct {
	Endpoint   string       // default https://www.bing.com/search
	Client     *http.Client // default a client with a 20 s timeout
	MaxResults int          // default 8, clamped to 10
}

// bingSearchTool returns the Eino web search tool (bing_search). The eino-ext
// search components were not usable here: DuckDuckGo's endpoint is
// unreachable from this network, and the Bing Web Search and Google Custom
// Search components both require paid API keys (Google is also unreachable).
// Bing's HTML results page needs no key, so this tool fetches it and parses
// the top results into title / URL / snippet lines.
func bingSearchTool(cfg bingSearchConfig) (tool.InvokableTool, error) {
	if cfg.Endpoint == "" {
		cfg.Endpoint = "https://www.bing.com/search"
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: 20 * time.Second}
	}
	if cfg.MaxResults <= 0 {
		cfg.MaxResults = 8
	}
	if cfg.MaxResults > 10 {
		cfg.MaxResults = 10
	}
	const desc = "Search the web with Bing. Use it for current events, facts you are unsure about, or to find pages worth opening with request_get. Returns numbered results with title, URL and snippet."
	return utils.InferTool("bing_search", desc, func(ctx context.Context, in *webSearchInput) (string, error) {
		q := strings.TrimSpace(in.Query)
		if q == "" {
			return "", errors.New("bing_search: query is empty")
		}
		n := in.Count
		if n <= 0 || n > cfg.MaxResults {
			n = cfg.MaxResults
		}
		results, err := bingSearch(ctx, cfg.Client, cfg.Endpoint, q, n)
		if err != nil {
			return "", err
		}
		if len(results) == 0 {
			return fmt.Sprintf("No results found for %q.", q), nil
		}
		var sb strings.Builder
		for i, r := range results {
			fmt.Fprintf(&sb, "%d. %s\n   %s\n", i+1, r.Title, r.URL)
			if r.Snippet != "" {
				fmt.Fprintf(&sb, "   %s\n", r.Snippet)
			}
		}
		return strings.TrimRight(sb.String(), "\n"), nil
	})
}

type webSearchInput struct {
	Query string `json:"query" jsonschema_description:"The search query, in the user's language or English"`
	Count int    `json:"count,omitempty" jsonschema_description:"How many results to return (1-10, default 8)"`
}

type webSearchResult struct {
	Title   string
	URL     string
	Snippet string
}

// bingSearch fetches Bing's HTML results page for query and parses up to max
// organic results.
func bingSearch(ctx context.Context, client *http.Client, endpoint, query string, max int) ([]webSearchResult, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("bing_search: bad endpoint: %w", err)
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("count", fmt.Sprint(max))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("bing_search: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("bing_search: read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("bing_search: %s", resp.Status)
	}
	results := parseBingResults(string(body), max)
	return results, nil
}

// parseBingResults extracts the organic results from Bing's results page.
// Each result is an <li class="b_algo"> holding an <h2><a href> title link and
// a snippet paragraph; the HTML is walked as a tree because the blocks nest
// lists, scripts and styled spans.
func parseBingResults(page string, max int) []webSearchResult {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return nil
	}
	var out []webSearchResult
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if len(out) >= max {
			return
		}
		if n.Type == html.ElementNode && n.Data == "li" && hasClass(n, "b_algo") {
			if r, ok := parseBingBlock(n); ok {
				out = append(out, r)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// parseBingBlock reads one b_algo list item: the first h2 anchor is the
// result link, the first paragraph is its snippet.
func parseBingBlock(li *html.Node) (webSearchResult, bool) {
	var r webSearchResult
	var h2 *html.Node
	var findH2 func(n *html.Node)
	findH2 = func(n *html.Node) {
		if h2 != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "h2" {
			h2 = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findH2(c)
		}
	}
	findH2(li)
	if h2 == nil {
		return r, false
	}
	var a *html.Node
	var findA func(n *html.Node)
	findA = func(n *html.Node) {
		if a != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" && attr(n, "href") != "" {
			a = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findA(c)
		}
	}
	findA(h2)
	if a == nil {
		return r, false
	}
	r.Title = cleanText(nodeText(a))
	r.URL = bingRealURL(attr(a, "href"))
	if r.Title == "" || r.URL == "" {
		return r, false
	}
	// Snippet: the first paragraph outside the heading. Bing puts it in
	// <p class="b_lineclamp..."> or <div class="b_caption"><p>.
	var p *html.Node
	var findP func(n *html.Node)
	findP = func(n *html.Node) {
		if p != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "p" {
			if t := cleanText(nodeText(n)); t != "" {
				p = n
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findP(c)
		}
	}
	findP(li)
	if p != nil {
		r.Snippet = cleanText(nodeText(p))
	}
	return r, true
}

// bingRealURL unwraps Bing's click-tracking links
// (https://www.bing.com/ck/a?...&u=a1<base64url>) to the target URL.
func bingRealURL(href string) string {
	href = strings.TrimSpace(href)
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if strings.Contains(u.Host, "bing.com") && strings.HasPrefix(u.Path, "/ck/a") {
		if enc := u.Query().Get("u"); strings.HasPrefix(enc, "a1") {
			if raw, err := base64.RawURLEncoding.DecodeString(enc[2:]); err == nil && len(raw) > 0 {
				return string(raw)
			}
		}
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

// nodeText concatenates the text nodes below n.
func nodeText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return sb.String()
}

func cleanText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
