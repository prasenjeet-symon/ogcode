package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// xAI's own API (api.x.ai/v1) is OpenAI-compatible Chat Completions with
// xAI's own listing conventions: per-model reasoning_effort capabilities,
// prices in USD cents per 100M tokens, and image/video generation models
// listed beside the chat ones. These tests pin the host wiring against the
// official docs (docs.grok.com openapi.json, verified 2026-12-10).

func TestXAIHostDetectionAndCollection(t *testing.T) {
	p := effortProvider("xai", "https://api.x.ai/v1")
	if got := p.effortHost(); got != hostXAI {
		t.Errorf("effortHost() = %v, want hostXAI", got)
	}
	if got := collectionFromBaseURL("https://api.x.ai/v1"); got != "xAI" {
		t.Errorf("collectionFromBaseURL(api.x.ai) = %q, want xAI", got)
	}
	// A lookalike host that merely contains the substring elsewhere still
	// resolves by substring, like every other host here.
	if !isXAIEndpoint("https://api.x.ai/v1") || isXAIEndpoint("https://api.openai.com/v1") {
		t.Errorf("isXAIEndpoint misclassifies an endpoint")
	}
}

func TestXAIEffortSpecs(t *testing.T) {
	cases := []struct {
		name   string
		p      *OpenAIProvider
		model  string
		levels []string
		deflt  string
	}{
		{"grok-4.7 takes low..xhigh, defaults high", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.7", lowToXHighEfforts, EffortHigh},
		{"grok-4.6 takes low..xhigh", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.6", lowToXHighEfforts, EffortHigh},
		{"grok-4.5 has no xhigh", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.5", lowToHighEfforts, EffortHigh},
		{"grok-4.3 is the only one that takes none, defaults low", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.3", noneToHighEfforts, EffortLow},
		{"grok-4.3 dated snapshot", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.3-0309", noneToHighEfforts, EffortLow},
		{"the -latest alias resolves like its base", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.7-latest", lowToXHighEfforts, EffortHigh},
		{"the 4.20 reasoning id takes low..xhigh", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.20-0309-reasoning", lowToXHighEfforts, EffortHigh},
		{"the 4.20 non-reasoning id takes nothing", effortProvider("xai", "https://api.x.ai/v1"), "grok-4.20-0309-non-reasoning", nil, ""},
		{"an unknown grok id gets no guessed ladder", effortProvider("xai", "https://api.x.ai/v1"), "grok-9.9", nil, ""},
		{"another vendor's model on xAI gets nothing", effortProvider("xai", "https://api.x.ai/v1"), "gpt-5.2", nil, ""},
		// The fetched listing is authoritative per model.
		{"the listing's ladder wins", effortProvider("xai", "https://api.x.ai/v1",
			ModelInfo{ID: "grok-4.7", Efforts: lowToHighEfforts, DefaultEffort: EffortMedium}), "grok-4.7", lowToHighEfforts, EffortMedium},
	}
	for _, c := range cases {
		spec := c.p.EffortSpec(c.model)
		if !slices.Equal(spec.Levels, c.levels) {
			t.Errorf("%s: levels %v, want %v", c.name, spec.Levels, c.levels)
		}
		if spec.Default != c.deflt {
			t.Errorf("%s: default %q, want %q", c.name, spec.Default, c.deflt)
		}
	}
}

func TestXAIOnTheWire(t *testing.T) {
	p := effortProvider("xai", "https://api.x.ai/v1")

	body, _ := captureWireRequest(t, p, effortRequest("grok-4.7", EffortHigh, true))
	if body["reasoning_effort"] != EffortHigh {
		t.Errorf("reasoning_effort = %v, want high", body["reasoning_effort"])
	}
	if body["parallel_tool_calls"] != true {
		t.Errorf("parallel_tool_calls = %v, want true (xAI documents it)", body["parallel_tool_calls"])
	}
	if _, ok := body["prompt_cache_key"]; ok {
		// CacheKey is empty on this request, so the field stays omitted.
		t.Errorf("prompt_cache_key sent with an empty cache key: %v", body["prompt_cache_key"])
	}
	so, _ := body["stream_options"].(map[string]any)
	if so["include_usage"] != true {
		t.Errorf("stream_options = %v, want include_usage true", body["stream_options"])
	}

	// A level the model refuses is dropped, never sent: "none" on grok-4.7
	// is a documented 400, and xhigh on grok-4.5 is not in its ladder.
	body, _ = captureWireRequest(t, p, effortRequest("grok-4.7", EffortNone, false))
	if _, ok := body["reasoning_effort"]; ok {
		t.Errorf("reasoning_effort none sent to grok-4.7, which refuses it: %v", body["reasoning_effort"])
	}
	body, _ = captureWireRequest(t, p, effortRequest("grok-4.5", EffortXHigh, true))
	if _, ok := body["reasoning_effort"]; ok {
		t.Errorf("reasoning_effort xhigh sent to grok-4.5, which has no xhigh: %v", body["reasoning_effort"])
	}
	// grok-4.3 does take none, and it rides without Thinking.
	body, _ = captureWireRequest(t, p, effortRequest("grok-4.3", EffortNone, false))
	if body["reasoning_effort"] != EffortNone {
		t.Errorf("reasoning_effort = %v, want none on grok-4.3", body["reasoning_effort"])
	}
	// JSON mode: xAI documents response_format json_object.
	req := effortRequest("grok-4.7", "", false)
	req.JSONResponse = true
	body, _ = captureWireRequest(t, p, req)
	if rf, _ := body["response_format"].(map[string]any); rf["type"] != "json_object" {
		t.Errorf("response_format = %v, want json_object", body["response_format"])
	}
}

func TestXAIReasoningEcho(t *testing.T) {
	p := effortProvider("xai", "https://api.x.ai/v1")
	if !p.EchoesReasoning() {
		t.Fatal("xAI must echo reasoning_content: its assistant message carries the field")
	}
	body, _ := captureWireRequest(t, p, echoRequest("grok-4.7", echoTurn()))
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("sent %d messages, want 4", len(msgs))
	}
	// Every assistant message carries reasoning_content, empty where there
	// was none — the shape xAI's Message schema documents.
	for i, want := range map[int]string{1: "read the file first", 3: ""} {
		m, _ := msgs[i].(map[string]any)
		rc, ok := m["reasoning_content"]
		if !ok || rc != want {
			t.Errorf("message %d: reasoning_content = %v (present %v), want %q", i, rc, ok, want)
		}
		if _, bad := m["reasoning"]; bad {
			t.Errorf("message %d: plain reasoning sent to xAI, which reads reasoning_content", i)
		}
	}
}

func TestXAIVendorSlotAndCustomProvider(t *testing.T) {
	// The Settings vendor slot: id "xai" derived from the preset collection,
	// pointed at api.x.ai — the collection must come back as xAI so the
	// picker groups Grok models under their own vendor.
	p, err := NewOpenAICompatibleProvider("xai", "xai-key", "https://api.x.ai/v1", "", "")
	if err != nil {
		t.Fatalf("NewOpenAICompatibleProvider: %v", err)
	}
	op := p.(*OpenAIProvider)
	if op.collection != "xAI" {
		t.Errorf("collection = %q, want xAI (inferred from the host)", op.collection)
	}
	if got := op.effortHost(); got != hostXAI {
		t.Errorf("effortHost() = %v, want hostXAI", got)
	}
}

// TestXAIFetchDynamicModels pins the listing translation against xAI's
// documented /v1/models shape: capabilities.reasoning_effort ladders,
// cents-per-100M prices, image-token price marking vision, and
// image-generation rows excluded.
func TestXAIFetchDynamicModels(t *testing.T) {
	listing := `{"object":"list","data":[
		{"id":"grok-4.7","aliases":["grok-4.7-latest"],"context_length":500000,"created":1776556800,"object":"model","owned_by":"xai",
		 "prompt_text_token_price":20000,"cached_prompt_text_token_price":5000,"prompt_image_token_price":20000,"completion_text_token_price":60000,
		 "prompt_text_token_price_long_context":40000,"completion_text_token_price_long_context":120000,"long_context_threshold":200000,
		 "capabilities":{"reasoning_effort":["low","medium","high","xhigh"],"default_reasoning_effort":"high"}},
		{"id":"grok-4.20-0309-non-reasoning","context_length":1000000,"object":"model","owned_by":"xai",
		 "prompt_text_token_price":12500,"cached_prompt_text_token_price":2000,"prompt_image_token_price":0,"completion_text_token_price":25000},
		{"id":"grok-imagine-image","context_length":1024,"object":"model","owned_by":"xai",
		 "image_price":400000000}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s, want /v1/models", r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer xai-key" {
			t.Errorf("Authorization = %q, want Bearer xai-key", auth)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(listing))
	}))
	defer srv.Close()

	p := &OpenAIProvider{id: "xai", apiKey: "xai-key", baseURL: srv.URL + "/v1", collection: "xAI"}
	// isXAIEndpoint keys on the host name; a test server is loopback, so pin
	// the production base URL for the gate and the stub for the fetch.
	p.baseURL = srv.URL + "/v1"
	prod := &OpenAIProvider{id: "xai", apiKey: "xai-key", baseURL: "https://api.x.ai/v1", collection: "xAI"}
	_ = prod

	models := p.fetchDynamicModels(context.Background())
	// The generation row must be excluded even through the loopback URL:
	// image_price with no token prices marks it on any xAI-shaped listing.
	var chat, imagine int
	for _, m := range models {
		if strings.HasPrefix(m.ID, "grok-imagine") {
			imagine++
		}
		if m.ID == "grok-4.7" {
			chat++
			if m.ContextWindow != 500000 {
				t.Errorf("grok-4.7 window = %d, want 500000", m.ContextWindow)
			}
			if !m.SupportsImages {
				t.Errorf("grok-4.7: prompt_image_token_price > 0 must mark vision")
			}
			if m.Collection != "xAI" {
				t.Errorf("collection = %q, want xAI", m.Collection)
			}
		}
	}
	if imagine != 0 {
		t.Errorf("image generation model offered as chat: %v", models)
	}
	if chat != 1 {
		t.Fatalf("grok-4.7 missing from fetched models: %v", models)
	}

	// Vision from the image-token price and the window are host-independent
	// (asserted above on the fetched rows); prices and the ladder are gated
	// on api.x.ai, so verify the pieces fetchDynamicModels composes.
	xp := &OpenAIProvider{id: "xai", apiKey: "xai-key", baseURL: "https://api.x.ai/v1", collection: "xAI"}
	var entry oaiModelEntry
	raw := []byte(`{"id":"grok-4.7","context_length":500000,"prompt_text_token_price":20000,"cached_prompt_text_token_price":5000,"prompt_image_token_price":20000,"completion_text_token_price":60000,"capabilities":{"reasoning_effort":["xhigh","low","high","medium"],"default_reasoning_effort":"high"}}`)
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatal(err)
	}
	if !isXAIEndpoint(xp.baseURL) {
		t.Fatal("prod provider must be recognised as xAI")
	}
	if v := xaiPricePerM(entry.PromptTextTokenPrice); v != 2.0 {
		t.Errorf("input price = %v, want 2.0 ($2/1M from 20000 cents/100M)", v)
	}
	if v := xaiPricePerM(entry.CachedPromptTextTokenPrice); v != 0.5 {
		t.Errorf("cache price = %v, want 0.5", v)
	}
	if v := xaiPricePerM(entry.CompletionTextTokenPrice); v != 6.0 {
		t.Errorf("output price = %v, want 6.0", v)
	}
	levels, def := xaiEfforts(entry.Capabilities)
	if !slices.Equal(levels, lowToXHighEfforts) || def != EffortHigh {
		t.Errorf("xaiEfforts = %v/%q, want low..xhigh/high sorted", levels, def)
	}
}
