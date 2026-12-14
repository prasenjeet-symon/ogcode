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
		{"the dotless grok-420 reasoning id takes low..xhigh", effortProvider("xai", "https://api.x.ai/v1"), "grok-420-reasoning", lowToXHighEfforts, EffortHigh},
		{"the dotless grok-420 non-reasoning id takes nothing", effortProvider("xai", "https://api.x.ai/v1"), "grok-420-non-reasoning", nil, ""},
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
	// The id "xai" is now the first-party slot (ProviderPriority reserves
	// it), so a user-saved vendor tab under that id is refused by the
	// compatible constructor — the slot owns it. The vendor *path* still
	// works under any other id pointed at api.x.ai: the collection must
	// come back as xAI so the picker groups Grok models under their vendor.
	if _, err := NewOpenAICompatibleProvider("xai", "xai-key", "https://api.x.ai/v1", "", ""); err == nil {
		t.Fatal("NewOpenAICompatibleProvider(xai) = nil error, want reserved-slot refusal")
	}
	p, err := NewOpenAICompatibleProvider("xai-work", "xai-key", "https://api.x.ai/v1", "", "")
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

// TestXAIFirstPartySlot pins the first-party xai slot: XAI_API_KEY env,
// NewXAIProvider/NewProviderWithConfig wiring, the compiled-in XGrokModels
// fallback before any fetch, and the text-only Grok rows reading text-only.
func TestXAIFirstPartySlot(t *testing.T) {
	t.Setenv("XAI_API_KEY", "xai-env-key")
	p := NewXAIProvider()
	if p.id != XAIProviderID || p.apiKey != "xai-env-key" || p.baseURL != "https://api.x.ai/v1" || p.collection != "xAI" {
		t.Fatalf("NewXAIProvider = id %q key %q base %q collection %q", p.id, p.apiKey, p.baseURL, p.collection)
	}
	if got := p.effortHost(); got != hostXAI {
		t.Errorf("effortHost() = %v, want hostXAI", got)
	}
	p2, err := NewProviderWithConfig(XAIProviderID, "saved-key", "")
	if err != nil {
		t.Fatalf("NewProviderWithConfig(xai): %v", err)
	}
	if op := p2.(*OpenAIProvider); op.apiKey != "saved-key" || op.baseURL != "https://api.x.ai/v1" {
		t.Errorf("slot wiring = key %q base %q, want saved-key / api.x.ai default", op.apiKey, op.baseURL)
	}
	// Before any fetch the slot serves the compiled catalogue, flagship first.
	models := p.Models()
	if len(models) != len(XGrokModels) {
		t.Fatalf("fallback = %d models, want %d (XGrokModels)", len(models), len(XGrokModels))
	}
	if models[0].ID != "grok-4.7" || !models[0].ActiveByDefault || models[0].ProviderID != XAIProviderID {
		t.Errorf("fallback head = %+v, want active grok-4.7 on the xai slot", models[0])
	}
	byID := map[string]ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
	}
	if m := byID["grok-420-reasoning"]; m.SupportsImages {
		t.Error("grok-420-reasoning is text-only (image price 0) but the fallback claims vision")
	}
	if m := byID["grok-4.7"]; !m.SupportsImages || m.LongContextThreshold != 200_000 || m.InputPricePerMLong != 4 {
		t.Errorf("grok-4.7 fallback = %+v, want vision + 200K long tier at $4 in", m)
	}
	// The slot is reserved like every other first-party id.
	found := false
	for _, id := range ProviderPriority {
		if id == XAIProviderID {
			found = true
		}
	}
	if !found {
		t.Error("xai missing from ProviderPriority (custom-provider reservations iterate it)")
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
		 "prompt_text_token_price_long_context":40000,"completion_text_token_price_long_context":120000,"cached_prompt_text_token_price_long_context":10000,"long_context_threshold":200000,
		 "capabilities":{"reasoning_effort":["low","medium","high","xhigh"],"default_reasoning_effort":"high"}},
		{"id":"grok-420-reasoning","context_length":1000000,"object":"model","owned_by":"xai",
		 "prompt_text_token_price":20000,"cached_prompt_text_token_price":2000,"prompt_image_token_price":0,"completion_text_token_price":80000,
		 "prompt_text_token_price_long_context":40000,"completion_text_token_price_long_context":160000,"cached_prompt_text_token_price_long_context":0,"long_context_threshold":128000},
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

// xaiHostTransport rewrites api.x.ai requests onto a loopback stub, so a test
// can run fetchDynamicModels with the production base URL (the host gate the
// vision and price rules key on) against a local server.
type xaiHostTransport struct {
	target string
	next   http.RoundTripper
}

func (t xaiHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	req2.URL.Scheme = "http"
	req2.URL.Host = t.target
	req2.Host = ""
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(req2)
}

// TestXAIFetchTextOnlyAndLongContext pins the two listing translations that
// only fire on api.x.ai itself: a text-only Grok (prompt_image_token_price 0)
// must NOT gain vision from the grok-4 name hint, and the long-context tier
// must land on the row so Cost() can apply it past the threshold.
func TestXAIFetchTextOnlyAndLongContext(t *testing.T) {
	listing := `{"object":"list","data":[
		{"id":"grok-420-reasoning","context_length":1000000,"object":"model","owned_by":"xai",
		 "prompt_text_token_price":20000,"cached_prompt_text_token_price":2000,"prompt_image_token_price":0,"completion_text_token_price":80000,
		 "prompt_text_token_price_long_context":40000,"completion_text_token_price_long_context":160000,"cached_prompt_text_token_price_long_context":0,"long_context_threshold":128000},
		{"id":"grok-4.7","context_length":500000,"object":"model","owned_by":"xai",
		 "prompt_text_token_price":20000,"cached_prompt_text_token_price":5000,"prompt_image_token_price":20000,"completion_text_token_price":60000,
		 "prompt_text_token_price_long_context":40000,"completion_text_token_price_long_context":120000,"cached_prompt_text_token_price_long_context":10000,"long_context_threshold":200000}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(listing))
	}))
	defer srv.Close()
	target := strings.TrimPrefix(srv.URL, "http://")
	old := http.DefaultTransport
	http.DefaultTransport = xaiHostTransport{target: target, next: old}
	t.Cleanup(func() { http.DefaultTransport = old })

	// fetchDynamicModels now rides proxyTransport() (internal/proxy), not
	// http.DefaultTransport, so the rewrite must be installed there too.
	// proxyTransport's factory is a variable for exactly this seam.
	savedNewBounded := newBoundedTransport
	t.Cleanup(func() { newBoundedTransport = savedNewBounded })
	newBoundedTransport = func() http.RoundTripper {
		return xaiHostTransport{target: target, next: savedNewBounded()}
	}

	p := &OpenAIProvider{id: "xai", apiKey: "xai-key", baseURL: "https://api.x.ai/v1", collection: "xAI"}
	models := p.fetchDynamicModels(context.Background())
	byID := map[string]ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
	}
	textOnly, ok := byID["grok-420-reasoning"]
	if !ok {
		t.Fatalf("grok-420-reasoning missing from fetched models: %v", models)
	}
	if textOnly.SupportsImages {
		t.Error("grok-420-reasoning: prompt_image_token_price 0 must override the grok-4 name hint (text-only)")
	}
	if textOnly.LongContextThreshold != 128_000 || textOnly.InputPricePerMLong != 4 || textOnly.OutputPricePerMLong != 16 {
		t.Errorf("grok-420-reasoning long tier = %d/%v/%v, want 128000/4/16", textOnly.LongContextThreshold, textOnly.InputPricePerMLong, textOnly.OutputPricePerMLong)
	}
	if textOnly.CacheReadPricePerMLong != 0 {
		t.Errorf("grok-420-reasoning cache-read long = %v, want 0 (listing 0 = standard rate stands)", textOnly.CacheReadPricePerMLong)
	}
	vision, ok := byID["grok-4.7"]
	if !ok {
		t.Fatalf("grok-4.7 missing from fetched models: %v", models)
	}
	if !vision.SupportsImages {
		t.Error("grok-4.7: prompt_image_token_price > 0 must mark vision")
	}
	if vision.LongContextThreshold != 200_000 || vision.InputPricePerMLong != 4 || vision.OutputPricePerMLong != 12 || vision.CacheReadPricePerMLong != 1 {
		t.Errorf("grok-4.7 long tier = %d/%v/%v/%v, want 200000/4/12/1", vision.LongContextThreshold, vision.InputPricePerMLong, vision.OutputPricePerMLong, vision.CacheReadPricePerMLong)
	}
	// The registry read agrees: catalogue text-only Grok stays text-only on xai.
	reg := NewRegistry()
	reg.Register(p)
	if reg.ModelSupportsImagesOn(XAIProviderID, "grok-420-reasoning") {
		t.Error("ModelSupportsImagesOn(xai, grok-420-reasoning) = true, want false (text-only)")
	}
}
