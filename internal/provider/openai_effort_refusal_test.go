package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// refusedEffortBody is Meta's answer to a level its model does not take: the
// 400 a user ladder listing "none" earns on every utility call.
const refusedEffortBody = `{"error":{"code":null,"message":"reasoning_effort 'none' is not supported for model 'muse-spark-1.3-contributor'. Supported values: [minimal, low, medium, high, xhigh, max]","param":"reasoning_effort","type":"invalid_request_error"}}`

// effortResponses is a fake transport that answers the first call with status
// and body, and every later call with an empty 200 stream, recording each
// decoded request body.
func effortResponses(t *testing.T, status int, body string) *[]map[string]any {
	t.Helper()
	saved := streamHTTPClient.Transport
	t.Cleanup(func() { streamHTTPClient.Transport = saved })

	var bodies []map[string]any
	sent := 0
	streamHTTPClient.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		sent++
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Errorf("decode request body: %v\n%s", err, raw)
		}
		bodies = append(bodies, decoded)
		if sent == 1 && status != http.StatusOK {
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    r,
		}, nil
	})
	return &bodies
}

// TestStreamChatStripsRefusedEffortAndRemembersIt pins the recovery for a host
// that refuses a level the user's ladder lists. The utility call behind the
// turn summary sends "none" by design, and Meta's API answers it with a 400;
// the call must still get its stream, and the next one must not pay for the
// same refusal.
func TestStreamChatStripsRefusedEffortAndRemembersIt(t *testing.T) {
	const model = "muse-spark-1.3-contributor"
	const providerID = "custom-api-meta-ai"
	setUserEffort(model, CustomModelInfo{
		Efforts:     []string{EffortNone, EffortMinimal, EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax},
		EffortField: "reasoning_effort",
	})
	t.Cleanup(func() {
		setUserEffort(model, CustomModelInfo{})
		rejectedEfforts.Delete(overrideKey(model, providerID))
	})

	bodies := effortResponses(t, http.StatusBadRequest, refusedEffortBody)
	p := &OpenAIProvider{id: providerID, apiKey: "k", baseURL: "https://api.meta.ai/v1"}
	// The turn-summary call: no Thinking, an explicit "none".
	req := StreamRequest{
		Model:    model,
		Effort:   EffortNone,
		Messages: []ModelMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	}

	ch, err := p.StreamChat(context.Background(), req)
	if err != nil {
		t.Fatalf("StreamChat = %v, want the stripped retry to open the stream", err)
	}
	for range ch {
	}

	if len(*bodies) != 2 {
		t.Fatalf("requests = %d, want 2 (the refused send plus one without the effort)", len(*bodies))
	}
	if got := (*bodies)[0]["reasoning_effort"]; got != EffortNone {
		t.Errorf("first request reasoning_effort = %v, want none", got)
	}
	for _, field := range []string{"reasoning_effort", "reasoning", "thinking", "enable_thinking"} {
		if _, ok := (*bodies)[1][field]; ok {
			t.Errorf("retried request still carries %s: %v", field, (*bodies)[1][field])
		}
	}

	// The refusal is remembered: the next call sends no effort and needs no
	// 400 to learn it again.
	*bodies = nil
	ch, err = p.StreamChat(context.Background(), req)
	if err != nil {
		t.Fatalf("second StreamChat = %v", err)
	}
	for range ch {
	}
	if len(*bodies) != 1 {
		t.Fatalf("second request took %d sends, want 1", len(*bodies))
	}
	if _, ok := (*bodies)[0]["reasoning_effort"]; ok {
		t.Errorf("second request still sends the refused level: %v", (*bodies)[0]["reasoning_effort"])
	}

	// A level the endpoint did take is untouched: what was learned is the
	// level, not the field.
	*bodies = nil
	ch, err = p.StreamChat(context.Background(), StreamRequest{
		Model:    model,
		Effort:   EffortHigh,
		Thinking: true,
		Messages: req.Messages,
	})
	if err != nil {
		t.Fatalf("third StreamChat = %v", err)
	}
	for range ch {
	}
	if got := (*bodies)[0]["reasoning_effort"]; got != EffortHigh {
		t.Errorf("reasoning_effort = %v, want high", got)
	}
}

// TestStreamChatStripsExplicitEffortRefusedOnUnknownHost pins the fallback for
// a proxied/custom endpoint: the explicit level is sent in reasoning_effort,
// and a host that refuses it gets the same stripped resend and remembered
// refusal as any known host.
func TestStreamChatStripsExplicitEffortRefusedOnUnknownHost(t *testing.T) {
	const model = "muse-ember-1.1"
	const providerID = "custom-api-meta-ai"
	t.Cleanup(func() { rejectedEfforts.Delete(overrideKey(model, providerID)) })

	bodies := effortResponses(t, http.StatusBadRequest, refusedEffortBody)
	p := &OpenAIProvider{id: providerID, apiKey: "k", baseURL: "http://127.0.0.1:9000/v1"}
	req := StreamRequest{
		Model:    model,
		Effort:   EffortMedium,
		Thinking: true,
		Messages: []ModelMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	}
	ch, err := p.StreamChat(context.Background(), req)
	if err != nil {
		t.Fatalf("StreamChat = %v, want the stripped retry to open the stream", err)
	}
	for range ch {
	}
	if len(*bodies) != 2 {
		t.Fatalf("requests = %d, want 2 (the refused send plus one without the effort)", len(*bodies))
	}
	if got := (*bodies)[0]["reasoning_effort"]; got != EffortMedium {
		t.Errorf("first request reasoning_effort = %v, want medium", got)
	}
	if _, ok := (*bodies)[1]["reasoning_effort"]; ok {
		t.Errorf("retried request still carries reasoning_effort: %v", (*bodies)[1]["reasoning_effort"])
	}
}

// TestStreamChatLeavesOther400sAlone keeps the blast radius: a 400 that is not
// about the effort must reach the caller, with the effort still in the body and
// no second send.
func TestStreamChatLeavesOther400sAlone(t *testing.T) {
	bodies := effortResponses(t, http.StatusBadRequest, `{"error":{"message":"messages: text content blocks must be non-empty"}}`)
	p := &OpenAIProvider{id: "openai", apiKey: "k", baseURL: "https://api.openai.com/v1"}

	_, err := p.StreamChat(context.Background(), StreamRequest{
		Model:    "gpt-5.2",
		Effort:   EffortLow,
		Thinking: true,
		Messages: []ModelMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	})
	if err == nil {
		t.Fatal("StreamChat = nil error, want the host's 400")
	}
	if len(*bodies) != 1 {
		t.Errorf("requests = %d, want 1", len(*bodies))
	}
}

func TestIsUnsupportedEffortMessage(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"Meta names the field first", refusedEffortBody, true},
		{"OpenAI names it last", `{"error":{"message":"Unsupported value: 'max' is not supported with this model for parameter 'reasoning_effort'","type":"invalid_request_error"}}`, true},
		{"a thinking switch", `{"error":{"message":"thinking is not supported for this model"}}`, true},
		{"enable_thinking", `{"error":{"message":"invalid parameter: enable_thinking is not allowed"}}`, true},
		{"a context overflow", `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`, false},
		{"an image refusal", `{"error":{"message":"image input is not supported by this model"}}`, false},
		{"a level list without a refusal", `{"error":{"message":"reasoning_effort must be one of low, high"}}`, false},
	}
	for _, c := range cases {
		if got := IsUnsupportedEffortMessage(c.body); got != c.want {
			t.Errorf("%s: IsUnsupportedEffortMessage = %v, want %v", c.name, got, c.want)
		}
	}
}
