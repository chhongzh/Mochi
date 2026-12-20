package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// bingFixture mimics Bing's results markup: two organic results (one direct
// link, one wrapped in the ck/a click tracker), a nested list and a script
// inside the item, and a non-result list item.
var bingFixture = `<!doctype html><html><body><ol id="b_results">
<li class="b_algo" data-id iid=SERP.1><link rel="stylesheet" href="x.css"/>
<h2><a target="_blank" href="https://go.dev/" h="ID=SERP,1">The <strong>Go</strong> Programming Language</a></h2>
<div class="b_caption"><p class="b_lineclamp2">Go is an open source programming language &amp; toolchain.</p>
<ul><li><a href="https://go.dev/doc/">Docs</a></li></ul></div></li>
<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?!&amp;&amp;p=abc&amp;u=a1` + base64.RawURLEncoding.EncodeToString([]byte("https://example.com/page?a=1&b=2")) + `&amp;ntb=1">Example
Page</a></h2><div class="b_caption"><p>First line of the snippet. Second   line.</p></div></li>
<li class="b_ans"><h2><a href="https://not-a-result.example/">Answer box</a></h2></li>
<li class="b_algo"><h2><a href="https://no-snippet.example/">No snippet here</a></h2></li>
</ol></body></html>`

func TestParseBingResults(t *testing.T) {
	got := parseBingResults(bingFixture, 10)
	if len(got) != 3 {
		t.Fatalf("results = %+v, want 3", got)
	}
	if got[0].Title != "The Go Programming Language" || got[0].URL != "https://go.dev/" || got[0].Snippet != "Go is an open source programming language & toolchain." {
		t.Errorf("result 0 = %+v", got[0])
	}
	// The click tracker is unwrapped to the target URL; whitespace collapses.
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

func TestBingSearchTool(t *testing.T) {
	var gotQuery, gotCount, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery, gotCount, gotUA = r.URL.Query().Get("q"), r.URL.Query().Get("count"), r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(bingFixture))
	}))
	defer srv.Close()

	tl, err := bingSearchTool(bingSearchConfig{Endpoint: srv.URL + "/search", MaxResults: 5})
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
	if !strings.Contains(gotUA, "Mozilla/5.0") {
		t.Errorf("User-Agent = %q", gotUA)
	}
	for _, want := range []string{"1. The Go Programming Language", "   https://go.dev/", "   Go is an open source programming language & toolchain.", "2. Example Page", "   https://example.com/page?a=1&b=2"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No snippet here") || strings.Contains(out, "Answer box") {
		t.Errorf("output should stop at count=2 and skip non-results:\n%s", out)
	}
	if _, err := tl.InvokableRun(context.Background(), `{"query":"  "}`); err == nil {
		t.Error("empty query returned nil error")
	}

	// Default count comes from MaxResults; no results yields a readable note.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCount = r.URL.Query().Get("count")
		w.Write([]byte("<html><body>nothing</body></html>"))
	}))
	defer srv2.Close()
	tl2, _ := bingSearchTool(bingSearchConfig{Endpoint: srv2.URL + "/search", MaxResults: 5})
	out, err = tl2.InvokableRun(context.Background(), `{"query":"zzzz"}`)
	if err != nil || !strings.Contains(out, "No results found") {
		t.Errorf("no-results output = %q, %v", out, err)
	}
	if gotCount != "5" {
		t.Errorf("default count = %q, want 5", gotCount)
	}
}

// TestBingSearchLive queries the real Bing results page. Skipped when the
// network is unavailable.
func TestBingSearchLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 12 * time.Second}
	results, err := bingSearch(ctx, client, "https://www.bing.com/search", "golang programming language", 5)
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
