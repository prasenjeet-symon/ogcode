package provider

import (
	"net"
	"net/http"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/proxy"
)

// proxyTransport is the transport for the provider's short, bounded
// calls (model-catalogue fetch, plan checks, transcription upload):
// http.DefaultTransport's shape, but resolving the proxy through
// internal/proxy so the stored setting and ALL_PROXY reach them exactly
// as they reach the streaming client, instead of only the environment
// variables http.DefaultTransport reads. A fresh transport per call
// keeps these one-shot clients from pooling against a route the
// settings screen may have just changed.
// newBoundedTransport is the factory behind proxyTransport, a
// variable so a test can swap in a rewriting RoundTripper (the xAI
// listing test rewrites api.x.ai onto a loopback stub through it).
var newBoundedTransport = func() http.RoundTripper {
	return &http.Transport{
		Proxy: proxy.ProxyFuncFor,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// proxyTransport builds one bounded transport (see newBoundedTransport).
func proxyTransport() http.RoundTripper {
	return newBoundedTransport()
}
