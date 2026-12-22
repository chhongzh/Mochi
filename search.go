package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"go.uber.org/zap"
	"golang.org/x/net/html"
	"resty.dev/v3"
)

const (
	defaultBingEndpoint      = "https://www.bing.com/search"
	defaultBraveEndpoint     = "https://api.search.brave.com/res/v1/web/search"
	defaultBraveHTMLEndpoint = "https://search.brave.com/search"
	defaultBingTimeout       = 8 * time.Second
	bingUserAgent            = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
)

type bingSearchConfig struct {
	Endpoint      string
	BraveEndpoint string
	Client        *resty.Client
	MaxResults    int
	// Timeout bounds one search request, whatever the client timeout is.
	Timeout time.Duration
}

// bingSearchTool returns the Eino web search tool. Brave is used when
// BRAVE_API_KEY is set; otherwise it uses Bing's keyless RSS endpoint with the
// HTML results page as a fallback.
func bingSearchTool(cfg bingSearchConfig) (tool.InvokableTool, error) {
	if cfg.Endpoint == "" {
		cfg.Endpoint = defaultBingEndpoint
	}
	if cfg.BraveEndpoint == "" {
		cfg.BraveEndpoint = defaultBraveHTMLEndpoint
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultBingTimeout
	}
	if cfg.Client == nil {
		cfg.Client = newResty(cfg.Timeout + 2*time.Second)
	}
	if cfg.MaxResults <= 0 {
		cfg.MaxResults = 8
	}
	if cfg.MaxResults > 10 {
		cfg.MaxResults = 10
	}
	braveKey := strings.TrimSpace(os.Getenv("BRAVE_API_KEY"))
	provider := "brave-html+bing"
	if braveKey != "" {
		provider = "brave-api"
	}
	logger.Info("search: provider", zap.String("provider", provider))
	const desc = "Search the web. Use it for current events, facts you are unsure about, or to find pages worth opening with request_get. Returns numbered results with title, URL and snippet."
	return utils.InferTool("bing_search", desc, func(ctx context.Context, in *webSearchInput) (string, error) {
		q := strings.TrimSpace(in.Query)
		if q == "" {
			return "", errors.New("bing_search: query is empty")
		}
		n := in.Count
		if n <= 0 || n > cfg.MaxResults {
			n = cfg.MaxResults
		}
		var results []webSearchResult
		var err error
		if braveKey != "" {
			results, err = braveSearch(ctx, cfg.Client, braveKey, q, n, cfg.Timeout)
		} else {
			results, err = braveHTMLSearch(ctx, cfg.Client, cfg.BraveEndpoint, q, n, cfg.Timeout)
			if err != nil || len(results) == 0 {
				results, err = bingSearch(ctx, cfg.Client, cfg.Endpoint, q, n, cfg.Timeout)
			}
		}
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

func bingSearch(ctx context.Context, client *resty.Client, endpoint, query string, max int, timeout time.Duration) ([]webSearchResult, error) {
	if timeout <= 0 {
		timeout = defaultBingTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp, err := client.R().
		SetContext(ctx).
		SetHeader("User-Agent", bingUserAgent).
		SetHeader("Accept", "application/rss+xml,application/xml,text/xml;q=0.9,text/html;q=0.8,*/*;q=0.7").
		SetHeader("Accept-Language", "en-US,en;q=0.9").
		SetQueryParams(map[string]string{
			"q":       query,
			"format":  "rss",
			"mkt":     "en-US",
			"setlang": "en",
			"count":   fmt.Sprint(max),
		}).
		Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("bing_search: %w", err)
	}
	if resp.StatusCode() >= 400 {
		return nil, fmt.Errorf("bing_search: %s", resp.Status())
	}
	body := resp.Bytes()
	if results := parseBingRSS(body, max); len(results) > 0 {
		return results, nil
	}
	return parseBingResults(resp.String(), max), nil
}

type braveResponse struct {
	Web struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
		} `json:"results"`
	} `json:"web"`
}

func braveSearch(ctx context.Context, client *resty.Client, key, query string, max int, timeout time.Duration) ([]webSearchResult, error) {
	if timeout <= 0 {
		timeout = defaultBingTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp, err := client.R().
		SetContext(ctx).
		SetHeader("Accept", "application/json").
		SetHeader("X-Subscription-Token", key).
		SetQueryParams(map[string]string{"q": query, "count": fmt.Sprint(max)}).
		Get(defaultBraveEndpoint)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	if resp.StatusCode() >= 400 {
		return nil, fmt.Errorf("search: %s: %.200s", resp.Status(), resp.String())
	}
	var body braveResponse
	if err := json.Unmarshal(resp.Bytes(), &body); err != nil {
		return nil, fmt.Errorf("search: decode: %w", err)
	}
	out := make([]webSearchResult, 0, min(len(body.Web.Results), max))
	for _, r := range body.Web.Results {
		if len(out) >= max {
			break
		}
		link := searchResultURL(r.URL)
		title := cleanText(r.Title)
		if title == "" || link == "" {
			continue
		}
		out = append(out, webSearchResult{Title: title, URL: link, Snippet: cleanText(r.Description)})
	}
	return out, nil
}

func braveHTMLSearch(ctx context.Context, client *resty.Client, endpoint, query string, max int, timeout time.Duration) ([]webSearchResult, error) {
	if timeout <= 0 {
		timeout = defaultBingTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	resp, err := client.R().
		SetContext(ctx).
		SetHeader("User-Agent", bingUserAgent).
		SetHeader("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8").
		SetHeader("Accept-Language", "en-US,en;q=0.9").
		SetQueryParams(map[string]string{"q": query, "source": "web"}).
		Get(endpoint)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	if resp.StatusCode() >= 400 {
		return nil, fmt.Errorf("search: %s", resp.Status())
	}
	return parseBraveHTML(resp.String(), max), nil
}

// parseBraveHTML reads the keyless Brave results page: every organic result is
// a div.snippet[data-type=web] holding a title, a displayed URL and a snippet.
func parseBraveHTML(page string, max int) []webSearchResult {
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
		if n.Type == html.ElementNode && n.Data == "div" && hasClass(n, "snippet") && attr(n, "data-type") == "web" {
			if r, ok := parseBraveBlock(n); ok {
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

func parseBraveBlock(n *html.Node) (webSearchResult, bool) {
	var r webSearchResult
	if t := findClass(n, "search-snippet-title"); t != nil {
		r.Title = cleanText(attr(t, "title"))
		if r.Title == "" {
			r.Title = cleanText(nodeText(t))
		}
	}
	if u := findClass(n, "snippet-url"); u != nil {
		r.URL = cleanText(nodeText(u))
		if !strings.Contains(r.URL, "://") {
			r.URL = "https://" + r.URL
		}
		r.URL = searchResultURL(r.URL)
	}
	if c := findClass(n, "content"); c != nil {
		r.Snippet = cleanText(nodeText(c))
	}
	return r, r.Title != "" && r.URL != ""
}

func findClass(n *html.Node, class string) *html.Node {
	if n.Type == html.ElementNode && hasClass(n, class) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findClass(c, class); found != nil {
			return found
		}
	}
	return nil
}

type bingRSSFeed struct {
	Items []struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		Description string `xml:"description"`
	} `xml:"channel>item"`
}

// parseBingRSS extracts results from Bing's format=rss feed.
func parseBingRSS(body []byte, max int) []webSearchResult {
	var feed bingRSSFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil
	}
	out := make([]webSearchResult, 0, min(len(feed.Items), max))
	for _, it := range feed.Items {
		if len(out) >= max {
			break
		}
		title, link := cleanText(it.Title), searchResultURL(it.Link)
		if title == "" || link == "" {
			continue
		}
		out = append(out, webSearchResult{Title: title, URL: link, Snippet: cleanText(it.Description)})
	}
	return out
}

// parseBingResults extracts the organic results from Bing's HTML results page.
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
	r.URL = searchResultURL(attr(a, "href"))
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

// searchResultURL unwraps Bing redirects and drops links that are not usable
// external pages (Bing's own hosts, translator redirects, caches).
func searchResultURL(raw string) string {
	href := bingRealURL(raw)
	if href == "" {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "bing.com" || strings.HasSuffix(host, ".bing.com") ||
		host == "bingj.com" || strings.HasSuffix(host, ".bingj.com") ||
		host == "microsofttranslator.com" || strings.HasSuffix(host, ".microsofttranslator.com") {
		return ""
	}
	return href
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
		enc := u.Query().Get("u")
		if !strings.HasPrefix(enc, "a1") {
			return ""
		}
		raw, err := base64.RawURLEncoding.DecodeString(enc[2:])
		if err != nil || len(raw) == 0 {
			return ""
		}
		return string(raw)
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
