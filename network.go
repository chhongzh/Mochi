package main

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	"resty.dev/v3"
)

var (
	proxyOnce sync.Once
	proxyURL  *url.URL
)

func initNetwork() {
	proxyOnce.Do(func() {
		proxyURL = detectProxy()
		if proxyURL == nil {
			return
		}
		logger.Info("network: proxy", zap.String("proxy", proxyURL.Redacted()))
		if tr, ok := http.DefaultTransport.(*http.Transport); ok {
			tr.Proxy = http.ProxyURL(proxyURL)
		}
	})
}

func newResty(timeout time.Duration) *resty.Client {
	initNetwork()
	c := resty.New().SetResponseBodyLimit(4 << 20)
	if timeout > 0 {
		c.SetTimeout(timeout)
	}
	if proxyURL != nil {
		c.SetProxy(proxyURL.String())
	}
	return c
}

func newHTTPClient(timeout time.Duration) *http.Client {
	c := newResty(timeout)
	h := &http.Client{Transport: c.Transport()}
	if timeout > 0 {
		h.Timeout = timeout
	}
	return h
}

// detectProxy uses the environment first, then the macOS system proxy that
// GUI-launched apps do not inherit.
func detectProxy() *url.URL {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				return u
			}
		}
	}
	if runtime.GOOS != "darwin" {
		return nil
	}
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return nil
	}
	vals := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " : ")
		if ok {
			vals[k] = strings.TrimSpace(v)
		}
	}
	makeURL := func(scheme, hostKey, portKey, onKey string) *url.URL {
		if vals[onKey] != "1" || vals[hostKey] == "" || vals[portKey] == "" {
			return nil
		}
		return &url.URL{Scheme: scheme, Host: net.JoinHostPort(vals[hostKey], vals[portKey])}
	}
	for _, u := range []*url.URL{
		makeURL("http", "HTTPSProxy", "HTTPSPort", "HTTPSEnable"),
		makeURL("http", "HTTPProxy", "HTTPPort", "HTTPEnable"),
		makeURL("socks5", "SOCKSProxy", "SOCKSPort", "SOCKSEnable"),
	} {
		if u != nil {
			return u
		}
	}
	return nil
}
