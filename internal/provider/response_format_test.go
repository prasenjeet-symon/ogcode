package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSendsJSONResponseFormatGate pins which hosts are offered json_object mode.
func TestSendsJSONResponseFormatGate(t *testing.T) {
	cases := []struct {
		name string
		p    *OpenAIProvider
		want bool
	}{
		{"openai by id", &OpenAIProvider{id: "openai"}, true},
		{"ollama by id", &OpenAIProvider{id: "ollama"}, true},
		{"openai by url", &OpenAIProvider{id: "x", baseURL: "https://api.openai.com/v1"}, true},
		{"deepseek by url", &OpenAIProvider{id: "deepseek", baseURL: "https://api.deepseek.com/v1"}, true},
		{"groq by url", &OpenAIProvider{id: "groq", baseURL: "https://api.groq.com/openai/v1"}, true},
		{"gemini by url", &OpenAIProvider{id: "gemini", baseURL: "https://generativelanguage.googleapis.com/v1beta/openai"}, true},
		{"ogx is excluded", &OpenAIProvider{id: OGXProviderID, baseURL: "https://ogx.ogcode.in/v1"}, false},
		{"unknown host", &OpenAIProvider{id: "custom", baseURL: "https://llm.example.com/v1"}, false},
	}
	for _, c := range cases {
		if got := c.p.sendsJSONResponseFormat(); got != c.want {
			t.Errorf("%s: sendsJSONResponseFormat() = %v, want %v", c.name, got, c.want)
		}
	}
}

// captureBody runs one StreamChat against a server that records the posted body.
func captureBody(t *testing.T, p *OpenAIProvider, req StreamRequest) oaiRequest {
	t.Helper()
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	p.baseURL = srv.URL

	ch, err := p.StreamChat(context.Background(), req)
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	for range ch { // drain so the request is actually sent
	}
	var parsed oaiRequest
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("posted body is not JSON: %v", err)
	}
	return parsed
}

// #8a — response_format:{json_object} is sent when the caller asks for JSON and
// the host supports it, and omitted otherwise.
func TestResponseFormatSentWhenRequestedAndSupported(t *testing.T) {
	msg := []ModelMessage{{Role: "user", Content: json.RawMessage(`"summarize this as JSON"`)}}

	// Supported host (ollama by id), JSON requested → sent.
	got := captureBody(t, &OpenAIProvider{id: "ollama"}, StreamRequest{Model: "m", Messages: msg, JSONResponse: true})
	if got.ResponseFormat == nil || got.ResponseFormat.Type != "json_object" {
		t.Errorf("response_format = %+v, want json_object", got.ResponseFormat)
	}

	// JSON requested but unsupported host → omitted (graceful: parser covers it).
	got = captureBody(t, &OpenAIProvider{id: "custom"}, StreamRequest{Model: "m", Messages: msg, JSONResponse: true})
	if got.ResponseFormat != nil {
		t.Errorf("response_format = %+v on an unsupported host, want nil", got.ResponseFormat)
	}

	// JSON not requested → omitted even on a supported host.
	got = captureBody(t, &OpenAIProvider{id: "ollama"}, StreamRequest{Model: "m", Messages: msg})
	if got.ResponseFormat != nil {
		t.Errorf("response_format = %+v without JSONResponse, want nil", got.ResponseFormat)
	}
}
