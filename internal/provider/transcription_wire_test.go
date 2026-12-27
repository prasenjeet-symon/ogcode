package provider

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The transcription wire, pinned against a real *OpenAIProvider behind an
// httptest server: multipart fields (file/model/language/response_format),
// auth, and the verbose_json parse — the vision_wire_test.go shape for the
// STT engine.
func TestTranscribeAudioWireShape(t *testing.T) {
	var mu sync.Mutex
	var got struct {
		auth        string
		contentType string
		fields      map[string]string
		file        []byte
		fileName    string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/v1/audio/transcriptions" {
			t.Errorf("path = %q, want /v1/audio/transcriptions", r.URL.Path)
		}
		got.auth = r.Header.Get("Authorization")
		got.contentType = r.Header.Get("Content-Type")
		mt, params, err := mime.ParseMediaType(got.contentType)
		if err != nil || mt != "multipart/form-data" {
			t.Errorf("content-type = %q (err %v), want multipart/form-data", got.contentType, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		got.fields = map[string]string{}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("next part: %v", err)
				break
			}
			body, _ := io.ReadAll(part)
			if part.FileName() != "" {
				got.fileName = part.FileName()
				got.file = body
			} else {
				got.fields[part.FormName()] = string(body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hello there","language":"en","duration":2.5,"segments":[{"start":0.5,"end":2.0,"text":"hello there"}]}`))
	}))
	defer srv.Close()

	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"
	p.apiKey = "sk-test"

	out, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{
		File:     []byte("wav-bytes"),
		Filename: "chunk-000001.wav",
		Model:    "gpt-transcribe",
		Language: "en",
	})
	if err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.auth != "Bearer sk-test" {
		t.Fatalf("authorization = %q, want Bearer sk-test (setChatHeaders auth)", got.auth)
	}
	if !strings.HasPrefix(got.contentType, "multipart/form-data") {
		t.Fatalf("content-type = %q, want multipart (setChatHeaders' JSON type must be overridden)", got.contentType)
	}
	if got.fileName != "chunk-000001.wav" || string(got.file) != "wav-bytes" {
		t.Fatalf("file part = %q %q, want chunk-000001.wav with the clip bytes", got.fileName, got.file)
	}
	if got.fields["model"] != "gpt-transcribe" || got.fields["response_format"] != "verbose_json" || got.fields["language"] != "en" {
		t.Fatalf("fields = %v, want model/response_format/language pinned", got.fields)
	}
	if out.Text != "hello there" || out.Language != "en" || out.Duration != 2.5 {
		t.Fatalf("result = %+v, want the parsed verbose_json", out)
	}
	if len(out.Segments) != 1 || out.Segments[0].Start != 0.5 || out.Segments[0].End != 2.0 || out.Segments[0].Text != "hello there" {
		t.Fatalf("segments = %+v, want the one canned segment", out.Segments)
	}
	// The provider satisfies the Transcriber seam.
	var _ Transcriber = p
	if !Transcribes(p) || AsTranscriber(p) == nil {
		t.Fatal("*OpenAIProvider must be a Transcriber")
	}
}

// An empty model falls back to the documented default id, and a non-200
// surfaces the status (never the clip) as the error.
func TestTranscribeAudioDefaultModelAndError(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, _ := r.MultipartReader()
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			body, _ := io.ReadAll(part)
			if part.FormName() == "model" {
				gotModel = string(body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"ok","language":"en","duration":1}`))
	}))
	defer srv.Close()
	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"
	if _, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{File: []byte("x"), Filename: "a.wav"}); err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	if gotModel != DefaultTranscriptionModel {
		t.Fatalf("model sent = %q, want the default %q", gotModel, DefaultTranscriptionModel)
	}

	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
	}))
	defer srvErr.Close()
	p.baseURL = srvErr.URL + "/v1"
	_, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{File: []byte("x"), Filename: "a.wav", Model: "nope"})
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("error = %v, want the 404 naming the model", err)
	}
}

// Word granularity: WordTimestamps sends timestamp_granularities[]=word
// beside verbose_json, and the words array parses back with each word
// trimmed.
func TestTranscribeAudioWordTimestamps(t *testing.T) {
	var mu sync.Mutex
	var gotFields map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, _ := r.MultipartReader()
		fields := map[string]string{}
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			body, _ := io.ReadAll(part)
			if part.FileName() == "" {
				fields[part.FormName()] = string(body)
			}
		}
		mu.Lock()
		gotFields = fields
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hello world","language":"en","duration":1.4,"segments":[{"start":0,"end":1.4,"text":"hello world"}],"words":[{"word":"hello","start":0.1,"end":0.7},{"word":" world","start":0.8,"end":1.3}]}`))
	}))
	defer srv.Close()
	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"
	out, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{
		File: []byte("wav-bytes"), Filename: "chunk-000001.wav", Model: "whisper-1", WordTimestamps: true,
	})
	if err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotFields["timestamp_granularities[]"] != "word" {
		t.Fatalf("fields = %v, want timestamp_granularities[]=word requested", gotFields)
	}
	if gotFields["response_format"] != "verbose_json" {
		t.Fatalf("response_format = %q, want verbose_json", gotFields["response_format"])
	}
	if len(out.Words) != 2 {
		t.Fatalf("words = %+v, want the two parsed words", out.Words)
	}
	if out.Words[0] != (AudioTranscriptionWord{Word: "hello", Start: 0.1, End: 0.7}) || out.Words[1] != (AudioTranscriptionWord{Word: "world", Start: 0.8, End: 1.3}) {
		t.Fatalf("words = %+v, want hello/world with the leading space trimmed", out.Words)
	}
}

// A model that rejects the word granularity with a 400 is retried once
// without timestamp_granularities[]: the retry succeeds and carries
// segments only, which is the signal the pipeline falls back on.
func TestTranscribeAudioWordGranularityFallback(t *testing.T) {
	var mu sync.Mutex
	var attempts []bool // whether each attempt asked for word granularity
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mr, _ := r.MultipartReader()
		asked := false
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			_, _ = io.ReadAll(part)
			if part.FormName() == "timestamp_granularities[]" {
				asked = true
			}
		}
		mu.Lock()
		attempts = append(attempts, asked)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if asked {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"timestamp_granularities is not supported for this model"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"text":"hello there","language":"en","duration":2,"segments":[{"start":0.5,"end":2.0,"text":"hello there"}]}`))
	}))
	defer srv.Close()
	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"
	out, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{
		File: []byte("wav-bytes"), Filename: "a.wav", Model: "gpt-4o-transcribe", WordTimestamps: true,
	})
	if err != nil {
		t.Fatalf("TranscribeAudio: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 2 || !attempts[0] || attempts[1] {
		t.Fatalf("attempt word-granularity flags = %v, want [true false]", attempts)
	}
	if len(out.Words) != 0 || len(out.Segments) != 1 || out.Segments[0].Text != "hello there" {
		t.Fatalf("result = %+v, want the segments-only retry", out)
	}
}

// The native engine's wire: a MessageAudio renders as an input_audio part
// beside the text part on a chat request — captured off the real
// StreamChat body.
func TestStreamChatRendersInputAudioPart(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"heard it\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"

	userJSON, _ := json.Marshal("transcribe this")
	req := StreamRequest{
		Model: "gpt-4o",
		Messages: []ModelMessage{{
			Role:    "user",
			Content: userJSON,
			Audio: []MessageAudio{{
				MediaType: "audio/mpeg",
				Format:    "mp3",
				Data:      "QUJD", // base64 "ABC"
			}},
		}},
	}
	ch, err := p.StreamChat(context.Background(), req)
	if err != nil {
		t.Fatalf("StreamChat: %v", err)
	}
	for range ch {
	}
	var wire struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				InputAudio *struct {
					Data   string `json:"data"`
					Format string `json:"format"`
				} `json:"input_audio"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatalf("decode request body: %v (%s)", err, body)
	}
	var found bool
	for _, m := range wire.Messages {
		for _, part := range m.Content {
			if part.Type == "input_audio" {
				found = true
				if part.InputAudio == nil || part.InputAudio.Data != "QUJD" || part.InputAudio.Format != "mp3" {
					t.Fatalf("input_audio part = %+v, want data/format carried", part.InputAudio)
				}
			}
		}
	}
	if !found {
		t.Fatalf("no input_audio part in %s", body)
	}
}

// AudioCapable is the pipeline's pre-flight: the OpenAI-authored provider
// renders audio parts, Anthropic refuses them.
func TestAudioCapableAndAnthropicRefusal(t *testing.T) {
	if !AudioCapable(NewOpenAIProvider()) {
		t.Fatal("*OpenAIProvider must be audio-capable")
	}
	ap := NewAnthropicProvider()
	if AudioCapable(ap) {
		t.Fatal("Anthropic must not report audio-capable")
	}
	userJSON, _ := json.Marshal("transcribe this")
	_, err := ap.StreamChat(context.Background(), StreamRequest{
		Model: "claude-sonnet-5-5",
		Messages: []ModelMessage{{
			Role:    "user",
			Content: userJSON,
			Audio:   []MessageAudio{{MediaType: "audio/wav", Format: "wav", Data: "QUJD"}},
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "audio") {
		t.Fatalf("Anthropic audio error = %v, want a loud refusal naming audio", err)
	}
}
