package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"resty.dev/v3"
)

var bingFixture = `<!doctype html><html><body><ol id="b_results">
<li class="b_algo" data-id iid=SERP.1><link rel="stylesheet" href="x.css"/>
<h2><a target="_blank" href="https://go.dev/" h="ID=SERP,1">The <strong>Go</strong> Programming Language</a></h2>
<div class="b_caption"><p class="b_lineclamp2">Go is an open source programming language &amp; toolchain.</p>
<ul><li><a href="https://go.dev/doc/">Docs</a></li></ul></div></li>
<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&amp;&amp;p=abc&amp;u=a1` + base64.RawURLEncoding.EncodeToString([]byte("https://example.com/page?a=1&b=2")) + `&amp;ntb=1">Example
Page</a></h2><div class="b_caption"><p>First line of the snippet. Second   line.</p></div></li>
<li class="b_ans"><h2><a href="https://not-a-result.example/">Answer box</a></h2></li>
<li class="b_algo"><h2><a href="https://no-snippet.example/">No snippet here</a></h2></li>
<li class="b_algo"><h2><a href="https://www.microsofttranslator.com/bv.aspx?from=&amp;to=en&amp;a=https://spam.example/">Translated spam</a></h2></li>
<li class="b_algo"><h2><a href="https://cc.bingj.com/cache.aspx?q=go">Cached</a></h2></li>
</ol></body></html>`

var bingRSSFixture = `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0"><channel><title>Bing: golang</title>
<item><title>The Go Programming Language</title><link>https://go.dev/</link><description>Go is an open source programming language &amp; toolchain.</description></item>
<item><title>Example Page</title><link>https://example.com/page?a=1&amp;b=2</link><description>First line of the snippet. Second   line.</description></item>
<item><title>Bing self link</title><link>https://www.bing.com/search?q=golang</link><description>skip</description></item>
<item><title>Translator redirect</title><link>https://www.microsofttranslator.com/bv.aspx?from=&amp;to=en&amp;a=https://spam.example/</link><description>skip</description></item>
<item><title>Cache link</title><link>https://cc.bingj.com/cache.aspx?q=golang</link><description>skip</description></item>
<item><title>Not a web page</title><link>javascript:void(0)</link><description>skip</description></item>
<item><title></title><link>https://untitled.example/</link><description>skip</description></item>
</channel></rss>`

func TestParseBingResults(t *testing.T) {
	got := parseBingResults(bingFixture, 10)
	if len(got) != 3 {
		t.Fatalf("results = %+v, want 3", got)
	}
	if got[0].Title != "The Go Programming Language" || got[0].URL != "https://go.dev/" || got[0].Snippet != "Go is an open source programming language & toolchain." {
		t.Errorf("result 0 = %+v", got[0])
	}
	if got[1].Title != "Example Page" || got[1].URL != "https://example.com/page?a=1&b=2" || got[1].Snippet != "First line of the snippet. Second line." {
		t.Errorf("result 1 = %+v", got[1])
	}
	if got[2].Title != "No snippet here" || got[2].URL != "https://no-snippet.example/" || got[2].Snippet != "" {
		t.Errorf("result 2 = %+v", got[2])
	}
	if n := len(parseBingResults(bingFixture, 2)); n != 2 {
		t.Errorf("max limit: got %d results, want 2", n)
	}
	if n := len(parseBingResults("<html><body>captcha</body></html>", 10)); n != 0 {
		t.Errorf("non-result page: got %d results", n)
	}
}

func TestParseBingRSS(t *testing.T) {
	got := parseBingRSS([]byte(bingRSSFixture), 10)
	if len(got) != 2 {
		t.Fatalf("results = %+v, want 2", got)
	}
	if got[0].Title != "The Go Programming Language" || got[0].URL != "https://go.dev/" || got[0].Snippet != "Go is an open source programming language & toolchain." {
		t.Errorf("result 0 = %+v", got[0])
	}
	if got[1].Title != "Example Page" || got[1].URL != "https://example.com/page?a=1&b=2" || got[1].Snippet != "First line of the snippet. Second line." {
		t.Errorf("result 1 = %+v", got[1])
	}
	if n := len(parseBingRSS([]byte(bingRSSFixture), 1)); n != 1 {
		t.Errorf("max limit: got %d results, want 1", n)
	}
	if n := len(parseBingRSS([]byte("<html><body>not xml</body></html>"), 10)); n != 0 {
		t.Errorf("non-RSS body: got %d results", n)
	}
}

func TestBingRealURL(t *testing.T) {
	enc := "a1" + base64.RawURLEncoding.EncodeToString([]byte("https://example.org/x"))
	cases := map[string]string{
		"https://example.com/":                          "https://example.com/",
		"//example.com/a":                               "https://example.com/a",
		"https://www.bing.com/ck/a?u=" + enc + "&ntb=1": "https://example.org/x",
		"javascript:void(0)":                            "",
		"/relative":                                     "",
	}
	for in, want := range cases {
		if got := bingRealURL(in); got != want {
			t.Errorf("bingRealURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchResultURL(t *testing.T) {
	cases := map[string]string{
		"https://go.dev/":                                 "https://go.dev/",
		"https://www.bing.com/search?q=go":                "",
		"https://cn.bing.com/search?q=go":                 "",
		"https://cc.bingj.com/cache.aspx?q=go":            "",
		"https://www.microsofttranslator.com/bv.aspx?a=x": "",
		"ftp://example.com/file":                          "",
	}
	for in, want := range cases {
		if got := searchResultURL(in); got != want {
			t.Errorf("searchResultURL(%q) = %q, want %q", in, got, want)
		}
	}
}

var braveHTMLFixture = `<html><body>
<div class="snippet svelte-x" data-pos="0" data-type="web">
  <a href="/go/v1/x"><div class="title search-snippet-title" title="The Go Programming Language">The Go Programming Language</div>
  <cite class="snippet-url desktop-small-regular">https://go.dev</cite></a>
  <div class="generic-snippet"><div class="content desktop-default-regular">Go is an open source programming language.</div></div>
</div>
<div class="snippet svelte-x" data-pos="1" data-type="web">
  <div class="title search-snippet-title" title="Junk">Junk</div>
  <cite class="snippet-url">https://www.bing.com/redirect</cite>
</div>
<div class="snippet svelte-x" data-pos="2" data-type="news">
  <div class="title search-snippet-title" title="News">News</div>
  <cite class="snippet-url">https://example.com/news</cite>
</div>
</body></html>`

func TestParseBraveHTML(t *testing.T) {
	results := parseBraveHTML(braveHTMLFixture, 5)
	if len(results) != 1 {
		t.Fatalf("results = %+v, want 1", results)
	}
	r := results[0]
	if r.Title != "The Go Programming Language" || r.URL != "https://go.dev" || !strings.Contains(r.Snippet, "open source") {
		t.Errorf("result = %+v", r)
	}
}

func TestBingSearchTool(t *testing.T) {
	var gotQuery, gotCount, gotUA, gotAcceptLang string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/brave" {
			w.Write([]byte("<html><body></body></html>"))
			return
		}
		gotQuery, gotCount = r.URL.Query().Get("q"), r.URL.Query().Get("count")
		gotUA, gotAcceptLang = r.Header.Get("User-Agent"), r.Header.Get("Accept-Language")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(bingFixture))
	}))
	defer srv.Close()

	tl, err := bingSearchTool(bingSearchConfig{Endpoint: srv.URL + "/search", BraveEndpoint: srv.URL + "/brave", MaxResults: 5})
	if err != nil {
		t.Fatal(err)
	}
	info, err := tl.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "bing_search" {
		t.Errorf("tool name = %q", info.Name)
	}
	out, err := tl.InvokableRun(context.Background(), `{"query":"golang language","count":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "golang language" || gotCount != "2" {
		t.Errorf("request query = %q count = %q", gotQuery, gotCount)
	}
	if !strings.Contains(gotUA, "Mozilla/5.0") || !strings.Contains(gotAcceptLang, "en-US") {
		t.Errorf("User-Agent = %q Accept-Language = %q", gotUA, gotAcceptLang)
	}
	for _, want := range []string{"1. The Go Programming Language", "   https://go.dev/", "   Go is an open source programming language & toolchain.", "2. Example Page", "   https://example.com/page?a=1&b=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No snippet here") || strings.Contains(out, "Answer box") || strings.Contains(out, "spam") {
		t.Errorf("output should stop at count=2 and skip filtered results:\n%s", out)
	}
	if _, err := tl.InvokableRun(context.Background(), `{"query":"  "}`); err == nil {
		t.Error("empty query returned nil error")
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/brave" {
			w.Write([]byte("<html><body></body></html>"))
			return
		}
		gotCount = r.URL.Query().Get("count")
		w.Write([]byte("<html><body>nothing</body></html>"))
	}))
	defer srv2.Close()
	tl2, _ := bingSearchTool(bingSearchConfig{Endpoint: srv2.URL + "/search", BraveEndpoint: srv2.URL + "/brave", MaxResults: 5})
	out, err = tl2.InvokableRun(context.Background(), `{"query":"zzzz"}`)
	if err != nil || !strings.Contains(out, "No results found") {
		t.Errorf("no-results output = %q, %v", out, err)
	}
	if gotCount != "5" {
		t.Errorf("default count = %q, want 5", gotCount)
	}
}

func TestBingSearchToolRSS(t *testing.T) {
	var gotFormat, gotMkt, gotLang string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/brave" {
			w.Write([]byte("<html><body></body></html>"))
			return
		}
		q := r.URL.Query()
		gotFormat, gotMkt, gotLang = q.Get("format"), q.Get("mkt"), q.Get("setlang")
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		w.Write([]byte(bingRSSFixture))
	}))
	defer srv.Close()

	tl, err := bingSearchTool(bingSearchConfig{Endpoint: srv.URL + "/search", BraveEndpoint: srv.URL + "/brave"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := tl.InvokableRun(context.Background(), `{"query":"golang language","count":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if gotFormat != "rss" || gotMkt != "en-US" || gotLang != "en" {
		t.Errorf("format=%q mkt=%q setlang=%q, want rss/en-US/en", gotFormat, gotMkt, gotLang)
	}
	for _, want := range []string{"1. The Go Programming Language", "   https://go.dev/", "2. Example Page", "   https://example.com/page?a=1&b=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "bing.com") || strings.Contains(out, "microsofttranslator") || strings.Contains(out, "Cache") {
		t.Errorf("output contains filtered links:\n%s", out)
	}
}

func TestBingSearchTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	start := time.Now()
	_, err := bingSearch(context.Background(), resty.New(), srv.URL+"/search", "golang", 5, 150*time.Millisecond)
	if err == nil {
		t.Fatal("slow server returned nil error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("timeout took %v, want ~150ms", elapsed)
	}
}

func TestBingSearchLive(t *testing.T) {
	if os.Getenv("MOCHI_LIVE") != "1" {
		t.Skip("set MOCHI_LIVE=1 to run live search tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	client := newResty(12 * time.Second)
	results, err := bingSearch(ctx, client, defaultBingEndpoint, "golang programming language", 5, defaultBingTimeout)
	if err != nil {
		t.Skip("bing not reachable:", err)
	}
	if len(results) == 0 {
		t.Skip("bing returned no parseable results (possibly a consent/captcha page)")
	}
	t.Logf("live bing results: %+v", results)
	found := false
	for _, r := range results {
		if r.Title == "" || r.URL == "" || !strings.HasPrefix(r.URL, "http") {
			t.Errorf("incomplete result: %+v", r)
		}
		if u, err := url.Parse(r.URL); err == nil && (strings.Contains(u.Host, "go.dev") || strings.Contains(u.Host, "golang")) {
			found = true
		}
	}
	if !found {
		t.Errorf("no go.dev/golang result among %+v", results)
	}
}
