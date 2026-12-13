package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The STT probe, the verdict cache and the typed HTTP error, pinned
// against a real *OpenAIProvider behind httptest servers: probe
// classification (200 / model-not-found / inconclusive), the registry
// cache TranscriptionModelsOn consults, ReplaceProviders clearing it, and
// IsTranscriptionNotFound reading the typed error's status.

// probeCapture records what one probe upload carried.
type probeCapture struct {
	mu        sync.Mutex
	path      string
	fileName  string
	fileBytes int
	fields    map[string]string
	auth      string
}

// probeServer answers every transcription probe with status/body and
// captures the multipart it received.
func probeServer(t *testing.T, cap *probeCapture, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		cap.mu.Lock()
		cap.path = req.URL.Path
		cap.auth = req.Header.Get("Authorization")
		cap.fields = map[string]string{}
		if mt, params, err := mime.ParseMediaType(req.Header.Get("Content-Type")); err == nil && mt == "multipart/form-data" {
			mr := multipart.NewReader(req.Body, params["boundary"])
			for {
				part, err := mr.NextPart()
				if err != nil {
					break
				}
				b, _ := io.ReadAll(part)
				if part.FileName() != "" {
					cap.fileName = part.FileName()
					cap.fileBytes = len(b)
				} else {
					cap.fields[part.FormName()] = string(b)
				}
			}
		}
		cap.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func probeProvider(srv *httptest.Server) *OpenAIProvider {
	p := NewOpenAIProvider()
	p.baseURL = srv.URL + "/v1"
	p.apiKey = "sk-test"
	return p
}

func TestProbeTranscriptionClassification(t *testing.T) {
	t.Run("200 is a definitive yes and uploads the silent WAV probe", func(t *testing.T) {
		cap := &probeCapture{}
		srv := probeServer(t, cap, http.StatusOK, `{"text":"","language":"en","duration":0.25}`)
		p := probeProvider(srv)
		ok, definitive, err := p.ProbeTranscription(context.Background(), "whisper-1")
		if err != nil || !ok || !definitive {
			t.Fatalf("ProbeTranscription = (%v, %v, %v), want (true, true, nil)", ok, definitive, err)
		}
		cap.mu.Lock()
		defer cap.mu.Unlock()
		if cap.path != "/v1/audio/transcriptions" {
			t.Errorf("path = %q, want /v1/audio/transcriptions", cap.path)
		}
		if cap.fileName != TranscriptionProbeFilename {
			t.Errorf("filename = %q, want %q", cap.fileName, TranscriptionProbeFilename)
		}
		// ~0.25 s of 16 kHz 16-bit mono silence: 4000 frames × 2 bytes
		// behind the 44-byte WAV header.
		if want := 44 + 8000; cap.fileBytes != want {
			t.Errorf("probe clip = %d bytes, want %d (0.25 s silent WAV)", cap.fileBytes, want)
		}
		if cap.fields["model"] != "whisper-1" || cap.fields["response_format"] != "verbose_json" {
			t.Errorf("fields = %v, want model/response_format pinned", cap.fields)
		}
		if cap.auth != "Bearer sk-test" {
			t.Errorf("authorization = %q, want the chat-call auth", cap.auth)
		}
		// The provider satisfies the prober seam, direct and wrapped.
		var _ TranscriptionProber = p
		if AsTranscriptionProber(p) == nil {
			t.Error("*OpenAIProvider must be a TranscriptionProber")
		}
	})

	t.Run("empty model defaults to DefaultTranscriptionModel", func(t *testing.T) {
		cap := &probeCapture{}
		srv := probeServer(t, cap, http.StatusOK, `{"text":"","duration":0.25}`)
		p := probeProvider(srv)
		if _, _, err := p.ProbeTranscription(context.Background(), "  "); err != nil {
			t.Fatalf("ProbeTranscription: %v", err)
		}
		cap.mu.Lock()
		defer cap.mu.Unlock()
		if cap.fields["model"] != DefaultTranscriptionModel {
			t.Errorf("model sent = %q, want the default %q", cap.fields["model"], DefaultTranscriptionModel)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"404 is a definitive no", http.StatusNotFound, `{"error":{"message":"not found"}}`},
		{"405 is a definitive no", http.StatusMethodNotAllowed, `{"error":{"message":"method not allowed"}}`},
		{"400 naming the model missing is a definitive no", http.StatusBadRequest, `{"error":{"message":"The model gpt-transcribe does not exist"}}`},
		{"400 model not found is a definitive no", http.StatusBadRequest, `{"error":{"message":"model not found"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := probeServer(t, &probeCapture{}, tc.status, tc.body)
			ok, definitive, err := probeProvider(srv).ProbeTranscription(context.Background(), "gpt-transcribe")
			if err != nil || ok || !definitive {
				t.Fatalf("ProbeTranscription = (%v, %v, %v), want (false, true, nil)", ok, definitive, err)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"401 is inconclusive", http.StatusUnauthorized, `{"error":{"message":"invalid api key"}}`},
		{"429 is inconclusive", http.StatusTooManyRequests, `{"error":{"message":"slow down"}}`},
		{"500 is inconclusive", http.StatusInternalServerError, `{"error":{"message":"boom"}}`},
		{"400 not naming a missing model is inconclusive", http.StatusBadRequest, `{"error":{"message":"invalid audio file"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := probeServer(t, &probeCapture{}, tc.status, tc.body)
			ok, definitive, err := probeProvider(srv).ProbeTranscription(context.Background(), "gpt-transcribe")
			if err == nil || ok || definitive {
				t.Fatalf("ProbeTranscription = (%v, %v, %v), want (false, false, err)", ok, definitive, err)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
				t.Errorf("error = %v, want the endpoint status in it", err)
			}
		})
	}

	t.Run("network failure is inconclusive", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close() // nothing listens now: dials are refused fast
		ok, definitive, err := probeProvider(srv).ProbeTranscription(context.Background(), "gpt-transcribe")
		if err == nil || ok || definitive {
			t.Fatalf("ProbeTranscription = (%v, %v, %v), want (false, false, err)", ok, definitive, err)
		}
	})
}

func TestTranscriptionEndpointCache(t *testing.T) {
	r := NewRegistry()
	// No verdicts: unknown, never a cached no.
	if ok, known := r.TranscriptionEndpointOK("openai", "gpt-transcribe"); ok || known {
		t.Fatalf("empty cache = (%v, %v), want (false, false)", ok, known)
	}
	r.SetTranscriptionEndpointOK("openai", "gpt-transcribe", false)
	if ok, known := r.TranscriptionEndpointOK("openai", "gpt-transcribe"); ok || !known {
		t.Fatalf("cached no = (%v, %v), want (false, true)", ok, known)
	}
	// Trimmed on the way in and out; case preserved exactly (model ids are
	// case-sensitive on the wire — see transcriptionKey).
	if _, known := r.TranscriptionEndpointOK("openai", "  gpt-transcribe  "); !known {
		t.Error("a trimmed lookup must find the verdict")
	}
	if _, known := r.TranscriptionEndpointOK("openai", "GPT-Transcribe"); known {
		t.Error("case must be preserved: GPT-Transcribe is a different id")
	}
	// Scoped per provider and per model.
	if _, known := r.TranscriptionEndpointOK("anthropic", "gpt-transcribe"); known {
		t.Error("a verdict must not leak across providers")
	}
	if _, known := r.TranscriptionEndpointOK("openai", "whisper-1"); known {
		t.Error("a verdict must not leak across models")
	}
	r.SetTranscriptionEndpointOK("openai", "gpt-transcribe", true)
	if ok, known := r.TranscriptionEndpointOK("openai", "gpt-transcribe"); !ok || !known {
		t.Fatalf("re-cached yes = (%v, %v), want (true, true)", ok, known)
	}
	// ReplaceProviders swaps the endpoint set — the cache earned against
	// the old endpoints is forgotten with them.
	r.ReplaceProviders(map[string]Provider{"openai": &fakeProvider{id: "openai"}})
	if ok, known := r.TranscriptionEndpointOK("openai", "gpt-transcribe"); ok || known {
		t.Fatalf("after ReplaceProviders = (%v, %v), want (false, false)", ok, known)
	}
}

func TestTranscriptionModelsOnExcludesCachedNo(t *testing.T) {
	r := NewRegistry()
	op := NewOpenAIProvider()
	op.baseURL = "http://127.0.0.1:1/v1" // unreachable on purpose: listing only
	// A listing naming only whisper-1 answers with just that id today.
	op.cachedModels = []ModelInfo{{ID: "whisper-1", ProviderID: "openai"}}
	r.Register(op)

	if got := r.TranscriptionModelsOn("openai"); len(got) != 1 || got[0] != "whisper-1" {
		t.Fatalf("TranscriptionModelsOn = %v, want [whisper-1]", got)
	}
	// A cached definitive not-ok for that provider excludes the id.
	r.SetTranscriptionEndpointOK("openai", "whisper-1", false)
	if got := r.TranscriptionModelsOn("openai"); len(got) != 0 {
		t.Fatalf("TranscriptionModelsOn after cached no = %v, want none", got)
	}
	// A cached ok for another provider changes nothing here, and the
	// exclusion is per provider: the same id on a second transcriber with
	// no verdict still answers.
	r.SetTranscriptionEndpointOK("other", "whisper-1", true)
	other := probeProvider(probeServer(t, &probeCapture{}, http.StatusOK, `{}`))
	other.id = "other"
	other.cachedModels = []ModelInfo{{ID: "whisper-1", ProviderID: "other"}}
	r.Register(other)
	if got := r.TranscriptionModelsOn("other"); len(got) != 1 || got[0] != "whisper-1" {
		t.Fatalf("TranscriptionModelsOn(other) = %v, want [whisper-1]", got)
	}
}

func TestTranscribeAudioTypedHTTPError(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		wantFound  bool
		wantStatus int
	}{
		{"404 names the model", http.StatusNotFound, `{"error":{"message":"model not found"}}`, true, http.StatusNotFound},
		{"405", http.StatusMethodNotAllowed, `method not allowed`, true, http.StatusMethodNotAllowed},
		{"400 model does not exist", http.StatusBadRequest, `{"error":{"message":"The model foo does not exist"}}`, true, http.StatusBadRequest},
		{"400 model not found", http.StatusBadRequest, `{"error":{"message":"model not found"}}`, true, http.StatusBadRequest},
		{"401 is not a missing model", http.StatusUnauthorized, `{"error":{"message":"invalid api key"}}`, false, http.StatusUnauthorized},
		{"400 bad audio is not a missing model", http.StatusBadRequest, `{"error":{"message":"invalid audio file"}}`, false, http.StatusBadRequest},
		{"500 is not a missing model", http.StatusInternalServerError, `{"error":{"message":"boom"}}`, false, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p := probeProvider(srv)
			_, err := p.TranscribeAudio(context.Background(), AudioTranscriptionRequest{File: []byte("x"), Filename: "a.wav", Model: "nope-model"})
			if err == nil {
				t.Fatal("TranscribeAudio on a non-200 must fail")
			}
			var he *TranscriptionHTTPError
			if !errors.As(err, &he) {
				t.Fatalf("error %T %q, want *TranscriptionHTTPError", err, err)
			}
			if he.StatusCode != tc.wantStatus || he.ProviderID != "openai" || he.Model != "nope-model" {
				t.Errorf("typed error = %+v, want status %d on openai/nope-model", he, tc.wantStatus)
			}
			if he.Body != tc.body {
				t.Errorf("Body = %q, want the endpoint excerpt %q", he.Body, tc.body)
			}
			// The message keeps today's shape exactly.
			wantMsg := fmt.Sprintf("transcribe via openai (model nope-model): endpoint returned %s: %s", transcriptionStatusText(tc.status), tc.body)
			if err.Error() != wantMsg {
				t.Errorf("message = %q, want %q", err.Error(), wantMsg)
			}
			if got := IsTranscriptionNotFound(err); got != tc.wantFound {
				t.Errorf("IsTranscriptionNotFound = %v, want %v", got, tc.wantFound)
			}
			// errors.As through a wrap (the pipeline wraps engine errors).
			if got := IsTranscriptionNotFound(fmt.Errorf("engine: %w", err)); got != tc.wantFound {
				t.Errorf("wrapped IsTranscriptionNotFound = %v, want %v", got, tc.wantFound)
			}
		})
	}
	if IsTranscriptionNotFound(nil) {
		t.Error("nil error is not a missing model")
	}
	if IsTranscriptionNotFound(errors.New("transcribe via openai (model x): endpoint returned 404 Not Found: model not found")) {
		t.Error("an untyped error carrying the words must not read as not-found")
	}
}
