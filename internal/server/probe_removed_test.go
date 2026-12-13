package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/bus"
	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// TestCatalogRefreshSendsNoCapabilityProbe pins the 2026-12-13 removal: a
// catalogue refresh may hit the provider's /models listing, but it must never
// send a chat request to discover image/audio support. The old code kicked a
// detached probe right after Persist, so the assertion waits long enough for
// that goroutine to have fired if it came back.
func TestCatalogRefreshSendsNoCapabilityProbe(t *testing.T) {
	srv := newTestServer(t)
	srv.bus = bus.New(8)

	var modelsHits, chatHits int32
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			atomic.AddInt32(&modelsHits, 1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"mystery-vision","object":"model"}]}`))
		case "/v1/chat/completions":
			atomic.AddInt32(&chatHits, 1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fake.Close()

	p, err := provider.NewOpenAICompatibleProvider("fakevendor", "k", fake.URL+"/v1", "", "")
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	srv.registry.ReplaceProviders(map[string]provider.Provider{"fakevendor": p})

	srv.refreshModelCatalogsNow(context.Background())

	// The removed probe ran detached; give that goroutine time to have fired.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if atomic.LoadInt32(&modelsHits) == 0 {
		t.Fatal("catalogue refresh never hit /v1/models; test would be vacuous")
	}
	if got := atomic.LoadInt32(&chatHits); got != 0 {
		t.Fatalf("catalogue refresh sent %d chat completion request(s); capability probing must not run", got)
	}
}
