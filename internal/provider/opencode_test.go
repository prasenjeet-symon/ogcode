package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// openCodeGateway stands in for the Console gateways: GET /models returns the
// lane's live-shape listing (cost/limit/modalities/type), POST
// /chat/completions records the body and headers.
func openCodeGateway(t *testing.T, models []string, seen *map[string]string, chatBody *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			data := []any{}
			for _, id := range models {
				data = append(data, map[string]any{
					"id": id, "name": "Pretty " + id, "object": "model", "type": "chat",
					"limit":      map[string]any{"context": 1048576, "output": 131072},
					"modalities": map[string]any{"input": []string{"text", "image/jpeg"}},
					"cost": map[string]any{"text": map[string]any{
						"input":  map[string]any{"price": 3, "cache": map[string]any{"read": 0.3}},
						"output": map[string]any{"price": 15},
					}},
				})
			}
			// A sibling lane's listing would also carry non-chat kinds — those
			// must never reach the picker.
			data = append(data, map[string]any{"id": "jev-1", "name": "J", "object": "model", "type": "decision"})
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if seen != nil {
				(*seen)["ua"] = r.Header.Get("User-Agent")
				(*seen)["sess"] = r.Header.Get(SessionHeaderName)
			}
			if chatBody != nil {
				_ = json.NewDecoder(r.Body).Decode(chatBody)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOpenCodeGatewayURL(t *testing.T) {
	t.Setenv("OPENCODE_GO_GATEWAY_URL", "  ")
	if got := OpenCodeGatewayURL(OpenCodeProviderID); got != DefaultOpenCodeGoGatewayURL {
		t.Errorf("blank env: got %q, want the default", got)
	}
	t.Setenv("OPENCODE_GO_GATEWAY_URL", " http://127.0.0.1:9999/go ")
	if got := OpenCodeGatewayURL(OpenCodeProviderID); got != "http://127.0.0.1:9999/go" {
		t.Errorf("env override: got %q (should be trimmed)", got)
	}
	t.Setenv("OPENCODE_ZEN_GATEWAY_URL", " http://127.0.0.1:9999/zen ")
	if got := OpenCodeGatewayURL(OpenCodeZenProviderID); got != "http://127.0.0.1:9999/zen" {
		t.Errorf("zen env override: got %q (should be trimmed)", got)
	}
}

func TestNewOpenCodeProviderRejectsEmptyToken(t *testing.T) {
	if _, err := NewOpenCodeProvider(OpenCodeProviderID, "   "); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := NewOpenCodeProvider("bogus", "tok"); err == nil {
		t.Fatal("unknown provider id accepted")
	}
	p, err := NewOpenCodeProvider(OpenCodeZenProviderID, " tok ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.ID() != OpenCodeZenProviderID || p.apiKey != "tok" {
		t.Errorf("got id=%q key=%q, want trimmed token under the zen id", p.ID(), p.apiKey)
	}
	if p.collection != "Zen" {
		t.Errorf("collection = %q, want Zen", p.collection)
	}
}

// TestOpenCodeCatalogFacts pins the whole lane mapping: only chat models, the
// gateway's own metered prices (USD/1M, not scaled), the limit envelope for
// the window, and modalities for vision — grouped under the lane's
// collection, all enabled, default resolved from the fetch.
func TestOpenCodeCatalogFacts(t *testing.T) {
	for lane, collection := range map[string]string{OpenCodeProviderID: "Go", OpenCodeZenProviderID: "Zen"} {
		seen := map[string]string{}
		srv := openCodeGateway(t, []string{"kimi-k3"}, &seen, nil)
		env := map[string]string{OpenCodeProviderID: "OPENCODE_GO_GATEWAY_URL", OpenCodeZenProviderID: "OPENCODE_ZEN_GATEWAY_URL"}[lane]
		t.Setenv(env, srv.URL)

		p, err := NewOpenCodeProvider(lane, "tok")
		if err != nil {
			t.Fatalf("%s: %v", lane, err)
		}
		got := p.RefreshCatalog(context.Background())
		if len(got) != 1 || got[0].ID != "kimi-k3" {
			t.Fatalf("%s: catalog = %+v, want only the chat model", lane, got)
		}
		m := got[0]
		if m.Name != "Pretty kimi-k3" || m.ProviderID != lane || m.Collection != collection {
			t.Errorf("%s: identity = %+v", lane, m)
		}
		if !m.ActiveByDefault {
			t.Errorf("%s: not enabled by default", lane)
		}
		if m.InputPricePerM != 3 || m.OutputPricePerM != 15 || m.CacheReadPricePerM != 0.3 {
			t.Errorf("%s: gateway prices = %v/%v/%v, want 3/15/0.3", lane, m.InputPricePerM, m.OutputPricePerM, m.CacheReadPricePerM)
		}
		if m.ContextWindow != 1048576 {
			t.Errorf("%s: window = %d, want the limit envelope", lane, m.ContextWindow)
		}
		if !m.SupportsImages {
			t.Errorf("%s: vision not detected from modalities", lane)
		}
		if p.defaultModel() != "kimi-k3" {
			t.Errorf("%s: default = %q", lane, p.defaultModel())
		}
	}
}

// TestOpenCodeChatHeaders pins the compliance contract: the session identity
// header, prompt_cache_key in the body, and the product User-Agent ride every
// chat request on both lanes.
func TestOpenCodeChatHeaders(t *testing.T) {
	for _, lane := range []string{OpenCodeProviderID, OpenCodeZenProviderID} {
		seen := map[string]string{}
		var body map[string]any
		srv := openCodeGateway(t, nil, &seen, &body)
		env := map[string]string{OpenCodeProviderID: "OPENCODE_GO_GATEWAY_URL", OpenCodeZenProviderID: "OPENCODE_ZEN_GATEWAY_URL"}[lane]
		t.Setenv(env, srv.URL)

		p, _ := NewOpenCodeProvider(lane, "tok")
		// The predicate and the body must agree: a carrier gets the key.
		if !p.sendsPromptCacheKey() || !SessionHeaderCarrier(p) {
			t.Fatalf("%s: must send prompt_cache_key and carry the session header", lane)
		}
		ch, err := p.StreamChat(context.Background(), StreamRequest{
			Model:    "m",
			Messages: []ModelMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
			CacheKey: "ses_abc",
		})
		if err != nil {
			t.Fatalf("%s StreamChat: %v", lane, err)
		}
		for range ch {
		}
		if seen["sess"] != "ses_abc" {
			t.Errorf("%s: %s = %q, want ses_abc", lane, SessionHeaderName, seen["sess"])
		}
		if got, _ := body["prompt_cache_key"].(string); got != "ses_abc" {
			t.Errorf("%s: prompt_cache_key = %v", lane, body["prompt_cache_key"])
		}
		if seen["ua"] != openCodeUserAgent() || !strings.HasPrefix(seen["ua"], "ogcode/") {
			t.Errorf("%s: User-Agent = %q, want ogcode/<version>", lane, seen["ua"])
		}
		// A non-carrier is left alone: no header, no key.
		plain := &OpenAIProvider{id: "openai", baseURL: "https://api.openai.com/v1"}
		if SessionHeaderCarrier(plain) || !plain.sendsPromptCacheKey() {
			t.Errorf("%s: openai carrier=%v (want false)", lane, SessionHeaderCarrier(plain))
		}
	}
}

// TestOpenCodeEmptyCatalogueHasNoFallback: a lane that grants nothing serves
// nothing — no static catalogue of things the key cannot reach.
func TestOpenCodeEmptyCatalogueHasNoFallback(t *testing.T) {
	srv := openCodeGateway(t, nil, nil, nil)
	t.Setenv("OPENCODE_GO_GATEWAY_URL", srv.URL)
	p, _ := NewOpenCodeProvider(OpenCodeProviderID, "tok")
	if got := p.RefreshCatalog(context.Background()); len(got) != 0 {
		t.Fatalf("got %d models from an empty lane, want none", len(got))
	}
	if list := p.Models(); len(list) != 0 {
		t.Fatalf("got %d models from an empty lane, want none", len(list))
	}
}

// TestOpenCodeCatalogCornerCases pins the listing fallbacks: a `cost.text`
// block that parses to all-zero falls back to the listing's own per-token
// pricing, an integer gateway price coerces instead of dropping to zero, and
// the chat-kind filter matches regardless of case.
func TestOpenCodeCatalogCornerCases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := []any{
			map[string]any{
				"id": "zero-cost", "name": "Zero Cost", "object": "model", "type": "chat",
				"limit":      map[string]any{"context": 1000},
				"modalities": map[string]any{"input": []string{"text"}},
				// cost.text present but unusable: falls back to pricing.
				"cost": map[string]any{"text": map[string]any{
					"input":  map[string]any{"price": 0},
					"output": map[string]any{"price": 0},
				}},
				"pricing": map[string]any{"prompt": "0.000003", "completion": "0.000015"},
			},
			map[string]any{
				"id": "int-cost", "name": "Int Cost", "object": "model", "type": "CHAT",
				"limit":      map[string]any{"context": 1000},
				"modalities": map[string]any{"input": []string{"text"}},
				"cost": map[string]any{"text": map[string]any{
					"input":  map[string]any{"price": 3},
					"output": map[string]any{"price": 15},
				}},
			},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OPENCODE_GO_GATEWAY_URL", srv.URL)
	p, _ := NewOpenCodeProvider(OpenCodeProviderID, "tok")
	got := p.RefreshCatalog(context.Background())
	if len(got) != 2 {
		t.Fatalf("catalog = %+v, want both chat models (case-insensitive kind)", got)
	}
	byID := map[string]ModelInfo{}
	for _, m := range got {
		byID[m.ID] = m
	}
	if m := byID["zero-cost"]; m.InputPricePerM != 3 || m.OutputPricePerM != 15 {
		t.Errorf("zero-cost prices = %v/%v, want the pricing fallback 3/15", m.InputPricePerM, m.OutputPricePerM)
	}
	if m := byID["int-cost"]; m.InputPricePerM != 3 || m.OutputPricePerM != 15 {
		t.Errorf("int-cost prices = %v/%v, want gateway int prices coerced to 3/15", m.InputPricePerM, m.OutputPricePerM)
	}
}
