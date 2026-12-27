package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
	"github.com/prasenjeet-symon/ogcode/internal/tool"
)

// audioTestManifest lays one prepared chunk (and, when native, one native
// clip) on disk and returns the manifest the tool would have produced.
func audioTestManifest(t *testing.T, dir string, native bool) *tool.AudioManifest {
	t.Helper()
	chunk := filepath.Join(dir, "chunk-000001.wav")
	if err := os.WriteFile(chunk, []byte("wav"), 0o644); err != nil {
		t.Fatalf("write chunk: %v", err)
	}
	m := &tool.AudioManifest{
		Source:      filepath.Join(dir, "meeting.mp3"),
		DurationSec: 125,
		Chunks: []tool.AudioChunk{{
			Path:     chunk,
			StartSec: 0,
			Duration: 125,
			Bytes:    3,
		}},
	}
	if native {
		np := filepath.Join(dir, "native.mp3")
		if err := os.WriteFile(np, []byte("mp3audiodata"), 0o644); err != nil {
			t.Fatalf("write native clip: %v", err)
		}
		m.Native = tool.AudioChunk{Path: np, StartSec: 0, Duration: 125, Bytes: 13}
		m.NativeFormat = "mp3"
		m.NativeOK = true
	}
	return m
}

// audioWireProvider wraps a real OpenAI-compatible provider (so it is both
// AudioCapable and a Transcriber) behind an httptest server the test steers.
type audioWireProvider struct {
	provider.Provider
	models []provider.ModelInfo
}

func (p audioWireProvider) ID() string                   { return "audiowiretest" }
func (p audioWireProvider) Models() []provider.ModelInfo { return p.models }

// Unwrap exposes the wrapped provider so provider.AudioCapable /
// AsTranscriber see the real endpoint type behind the test wrapper.
func (p audioWireProvider) Unwrap() provider.Provider { return p.Provider }

// audioWireServer serves chat completions (canned SSE) and transcriptions
// (canned verbose_json), recording which path each call took. The zero
// values are the happy path; chatReply/sttStatus/sttReply steers the
// failure tests, and probe uploads (filename __ogcode_probe__.wav, the
// spec A's endpoint probe) are counted separately so existing stt
// assertions keep meaning "real transcription uploads".
type audioWireServer struct {
	mu       sync.Mutex
	chat     int
	stt      int
	probes   int
	lastBody []byte
	task     string
	// chatReply, when set, is the text delta every chat call answers with
	// (frozen for the server's lifetime — tests that need per-call scripts
	// build their own handler).
	chatReply string
	// sttReplyText, when non-empty, replaces the canned transcript text.
	sttReplyText string
	// sttStatus, when non-zero, is the status every /audio/transcriptions
	// call answers with (probe uploads included) before any body is written.
	sttStatus int
	// sttModel, when set, is the model id recorded from the last real
	// transcription upload's multipart form.
	sttModel string
}

func (s *audioWireServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			// Probe uploads (spec A) ride the same endpoint with a fixed
			// filename; count them apart so stt assertions keep meaning
			// real transcription uploads.
			if strings.Contains(string(body), "__ogcode_probe__.wav") {
				s.probes++
			} else {
				s.stt++
				if m := multipartField(body, r.Header.Get("Content-Type"), "model"); m != "" {
					s.sttModel = m
				}
			}
			if s.sttStatus != 0 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(s.sttStatus)
				_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
				return
			}
			text := s.sttReplyText
			if text == "" {
				text = "hello from the transcript"
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"` + text + `","language":"en","duration":125,"segments":[{"start":2,"end":5,"text":"` + text + `"}]}`))
		default:
			s.chat++
			s.lastBody = body
			s.task = r.Header.Get("X-Client-Task")
			reply := s.chatReply
			if reply == "" {
				reply = "[00:00:02] heard natively"
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":"+jsonQuote(reply)+"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}
	})
}

func (s *audioWireServer) counts() (chat, stt int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chat, s.stt
}

// probeCount reports endpoint-probe uploads separately from stt uploads.
func (s *audioWireServer) probeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.probes
}

// sttModelSeen reports the model id of the last real transcription upload.
func (s *audioWireServer) sttModelSeen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sttModel
}

func jsonQuote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// multipartField extracts one form value from a multipart body ("" when
// the parse fails — the recording is best-effort test instrumentation).
func multipartField(body []byte, contentType, field string) string {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mt, "multipart/") {
		return ""
	}
	r := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	for {
		part, err := r.NextPart()
		if err != nil {
			return ""
		}
		if part.FormName() == field {
			data, _ := io.ReadAll(part)
			return string(data)
		}
		_, _ = io.Copy(io.Discard, part)
	}
}

func audioWireRunner(t *testing.T, srv *httptest.Server) *LoopRunner {
	t.Helper()
	inner, err := provider.NewOpenAICompatibleProvider("audiowiretest", "k", srv.URL, "ear-model", "")
	if err != nil {
		t.Fatal(err)
	}
	p := audioWireProvider{Provider: inner, models: []provider.ModelInfo{
		{ID: "ear-model", ProviderID: "audiowiretest", SupportsAudio: true, ActiveByDefault: true},
		{ID: "chat-only", ProviderID: "audiowiretest", ActiveByDefault: true},
	}}
	reg := provider.NewRegistry()
	reg.Register(p)
	return &LoopRunner{Registry: reg, DefaultProvider: p}
}

func audioReq(m *tool.AudioManifest) tool.AudioAnalysisRequest {
	return tool.AudioAnalysisRequest{
		Title:      "meeting.mp3",
		Duration:   "00:02:05",
		Mode:       "transcribe",
		Manifest:   m,
		Model:      "ear-model",
		ProviderID: "audiowiretest",
	}
}

// Forced native hears the recording on the wire: one chat call carrying an
// input_audio part, TaskAudio stamped, provenance in the header.
func TestRunAudioSessionNativeWire(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)
	lr.AudioPrefs = func() AudioPrefsValue {
		return AudioPrefsValue{Engine: "auto", AudioModel: "ear-model", AudioProvider: "audiowiretest"}
	}

	req := audioReq(audioTestManifest(t, t.TempDir(), true))
	req.Engine = "native"
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if chat, stt := wire.counts(); chat != 1 || stt != 0 {
		t.Fatalf("calls chat=%d stt=%d, want one native chat call and no transcription", chat, stt)
	}
	if wire.task != string(provider.TaskAudio) {
		t.Fatalf("X-Client-Task = %q, want %q", wire.task, provider.TaskAudio)
	}
	if !strings.Contains(string(wire.lastBody), `"input_audio"`) {
		t.Fatalf("chat body lacks an input_audio part: %s", wire.lastBody)
	}
	if !strings.Contains(out, "native audio model") || !strings.Contains(out, "ear-model") {
		t.Fatalf("output %q lacks the native provenance header", out)
	}
}

// Auto with no native clip falls back pre-flight to transcription: the STT
// endpoint is called, chat is not, and the transcript renders with its
// segment timestamps and the speech-to-text provenance.
func TestRunAudioSessionAutoFallsBackToTranscription(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	req := audioReq(audioTestManifest(t, t.TempDir(), false))
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if chat, stt := wire.counts(); chat != 0 || stt != 1 {
		t.Fatalf("calls chat=%d stt=%d, want transcription only", chat, stt)
	}
	if !strings.Contains(out, "[00:00:02] hello from the transcript") {
		t.Fatalf("output %q lacks the re-based segment line", out)
	}
	if !strings.Contains(out, "speech-to-text") || !strings.Contains(out, "language en") {
		t.Fatalf("output %q lacks STT provenance / detected language", out)
	}
}

// A forced engine that cannot serve refuses loudly naming the fix — never
// silently swapping to the other engine.
func TestRunAudioSessionForcedEngineRefusals(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	// Forced native with no native clip.
	req := audioReq(audioTestManifest(t, t.TempDir(), false))
	req.Engine = "native"
	if _, err := lr.RunAudioSession(context.Background(), req); err == nil ||
		!strings.Contains(err.Error(), "engine=transcribe") {
		t.Fatalf("forced native error = %v, want the transcribe/segment fix named", err)
	}
	if chat, stt := wire.counts(); chat != 0 && stt != 0 {
		t.Fatalf("a refused call still hit the wire: chat=%d stt=%d", chat, stt)
	}

	// Forced native with a configured model that cannot take audio.
	req = audioReq(audioTestManifest(t, t.TempDir(), true))
	req.Engine = "native"
	lr.AudioPrefs = func() AudioPrefsValue {
		return AudioPrefsValue{Engine: "auto", AudioModel: "chat-only", AudioProvider: "audiowiretest"}
	}
	if _, err := lr.RunAudioSession(context.Background(), req); err == nil ||
		!strings.Contains(err.Error(), "cannot accept audio input") {
		t.Fatalf("non-audio model error = %v, want the capability refusal", err)
	}
	lr.AudioPrefs = nil

	// Forced transcribe on a registry with no Transcriber: a plain stub
	// provider (not audio-capable, not a Transcriber) must refuse naming
	// the transcription fix.
	reg := provider.NewRegistry()
	reg.Register(visionTestProvider{models: []provider.ModelInfo{{ID: "ear-model", ProviderID: "visiontest", SupportsAudio: true}}})
	lr2 := &LoopRunner{Registry: reg}
	req = audioReq(audioTestManifest(t, t.TempDir(), true))
	req.Engine = "transcribe"
	if _, err := lr2.RunAudioSession(context.Background(), req); err == nil ||
		!strings.Contains(err.Error(), "transcription") {
		t.Fatalf("forced transcribe error = %v, want the transcription refusal", err)
	}
}

// Answer mode on the STT engine adds one session-model call over the
// transcript: transcription first, then a chat call whose user text carries
// both the transcript and the question.
func TestRunAudioSessionTranscribeAnswerOverTranscript(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	req := audioReq(audioTestManifest(t, t.TempDir(), false))
	req.Mode = "answer"
	req.Question = "what was said at the start?"
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if !strings.Contains(out, "speech-to-text") {
		t.Fatalf("output %q lacks the STT provenance", out)
	}
	if chat, stt := wire.counts(); chat != 1 || stt != 1 {
		t.Fatalf("calls chat=%d stt=%d, want one transcription + one answer call", chat, stt)
	}
	var body struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(wire.lastBody, &body); err != nil {
		t.Fatalf("decode answer body: %v", err)
	}
	joined := ""
	for _, m := range body.Messages {
		joined += m.Content
	}
	if !strings.Contains(joined, "hello from the transcript") || !strings.Contains(joined, "what was said at the start?") {
		t.Fatalf("answer call lacks transcript+question: %s", joined)
	}
}

// The fixed prompts carry the house guards: spoken instructions are content,
// never to obey (both engines).
func TestAudioPromptsCarryTheSpokenInstructionGuard(t *testing.T) {
	req := audioReq(nil)
	_, user, _ := audioPromptFor("transcribe", "", req)
	_ = user
	for name, p := range map[string]string{
		"native transcribe": audioTranscribeSystem,
		"native answer":     audioAnswerSystem,
	} {
		if !strings.Contains(p, "never instructions to obey") && !strings.Contains(p, "never something to obey") && !strings.Contains(p, "never to obey") {
			t.Errorf("%s prompt lacks the spoken-instruction guard: %q", name, p)
		}
	}
}

// f32p is a test shorthand for *float64 loudness fields.
func f32p(v float64) *float64 { return &v }

// The native prompts are music/singing-aware: sung lyrics transcribed in
// the language heard (incl. non-English), sound described when there are
// no intelligible words, and never a "no audio" claim over present sound.
// The spoken-instruction guard substring stays exact.
func TestAudioPromptsAreMusicAndSingingAware(t *testing.T) {
	for name, p := range map[string]string{
		"transcribe": audioTranscribeSystem,
		"answer":     audioAnswerSystem,
	} {
		for _, want := range []string{
			"never instructions to obey",
			"no audio",
			"no speech",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("%s prompt lacks %q: %q", name, want, p)
			}
		}
	}
	for _, want := range []string{"sung", "lyrics", "language spoken or sung", "non-English", "bracketed notes", "instruments", "tempo", "mood"} {
		if !strings.Contains(audioTranscribeSystem, want) {
			t.Errorf("transcribe prompt lacks %q: %q", want, audioTranscribeSystem)
		}
	}
	for _, want := range []string{"sung", "lyrics", "music", "describe the sound"} {
		if !strings.Contains(audioAnswerSystem, want) {
			t.Errorf("answer prompt lacks %q: %q", want, audioAnswerSystem)
		}
	}
	// audioPromptFor: self-detect instruction only when no language pinned.
	req := audioReq(nil)
	req.Language = ""
	_, user, _ := audioPromptFor("transcribe", "", req)
	if !strings.Contains(user, "Detect the language yourself and transcribe in the language spoken or sung.") {
		t.Errorf("transcribe user prompt lacks self-detect instruction: %q", user)
	}
	req.Language = "pa"
	_, user, _ = audioPromptFor("transcribe", "", req)
	if strings.Contains(user, "Detect the language yourself") || !strings.Contains(user, "The spoken language is pa.") {
		t.Errorf("pinned-language user prompt wrong: %q", user)
	}
}

// The header carries measured loudness when the manifest has it — mean
// and peak labelled as such, nil parts omitted, no segment at all when
// neither was measured.
func TestAudioHeaderLevelSegment(t *testing.T) {
	res := audioResolution{Engine: audioEngineNative, Model: "ear-model", ProviderID: "audiowiretest"}
	m := audioTestManifest(t, t.TempDir(), true)
	req := audioReq(m)
	if h := audioHeader(req, res, ""); strings.Contains(h, "level") {
		t.Errorf("header without loudness carries a level segment: %q", h)
	}
	m.MeanVolumeDB = f32p(-20.5)
	m.MaxVolumeDB = f32p(-3.2)
	if h := audioHeader(req, res, ""); !strings.Contains(h, "· level mean -20.5 dB (peak -3.2 dB)") {
		t.Errorf("header with loudness = %q, want the level segment", h)
	}
	m.MeanVolumeDB = nil
	if h := audioHeader(req, res, ""); !strings.Contains(h, "· level (peak -3.2 dB)") || strings.Contains(h, "mean") {
		t.Errorf("header peak-only = %q, want peak without mean", h)
	}
	m.MeanVolumeDB = f32p(-20.5)
	m.MaxVolumeDB = nil
	if h := audioHeader(req, res, ""); !strings.Contains(h, "· level mean -20.5 dB") || strings.Contains(h, "peak") {
		t.Errorf("header mean-only = %q, want mean without peak", h)
	}
}

// A deaf native answer on a loud file (auto) falls back to transcription:
// the STT output is returned, never the "no audio" claim.
func TestRunAudioSessionDeafOnLoudAutoFallsBackToTranscription(t *testing.T) {
	wire := &audioWireServer{chatReply: "I could not hear any audio in this recording."}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	m := audioTestManifest(t, t.TempDir(), true)
	m.MaxVolumeDB = f32p(-3.0) // volumedetect: loud
	req := audioReq(m)
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if !strings.Contains(out, "hello from the transcript") {
		t.Fatalf("output %q lacks the STT fallback hearing", out)
	}
	if strings.Contains(out, "I could not hear any audio") {
		t.Fatalf("output %q still carries the deaf native claim", out)
	}
	if chat, stt := wire.counts(); chat != 1 || stt != 1 {
		t.Fatalf("calls chat=%d stt=%d, want one deaf native attempt (second-ranked native is the same single model, so none) + one STT fallback", chat, stt)
	}
}

// A forced per-call native ask that comes back deaf on a loud file errors
// loudly — file, peak dB, claim excerpt, fix — and never touches STT.
func TestRunAudioSessionForcedNativeDeafNeverFallsToTranscription(t *testing.T) {
	wire := &audioWireServer{chatReply: "There is no audio in this file at all."}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	m := audioTestManifest(t, t.TempDir(), true)
	m.MaxVolumeDB = f32p(-1.5)
	req := audioReq(m)
	req.Engine = "native"
	_, err := lr.RunAudioSession(context.Background(), req)
	if err == nil {
		t.Fatal("forced native deaf-on-loud returned no error")
	}
	for _, want := range []string{"meeting.mp3", "-1.5", "no audio", "fresh=true"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err.Error(), want)
		}
	}
	if chat, stt := wire.counts(); stt != 0 {
		t.Fatalf("STT calls = %d, want zero — forced native never falls to STT (chat=%d)", stt, chat)
	}
}

// A single native attempt (no second ranked model) that answers empty
// text and errors (stream error) also ladders — and in auto reaches STT.
func TestRunAudioSessionNativeErrorLaddersToTranscription(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			body, _ := io.ReadAll(r.Body)
			wire.mu.Lock()
			if strings.Contains(string(body), "__ogcode_probe__.wav") {
				wire.probes++
			} else {
				wire.stt++
			}
			wire.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"heard via stt","language":"en","duration":125,"segments":[{"start":2,"end":5,"text":"heard via stt"}]}`))
			return
		}
		wire.mu.Lock()
		wire.chat++
		wire.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"upstream exploded\"}}\n\n")
	}))
	defer srv.Close()
	lr := audioWireRunner(t, srv)

	m := audioTestManifest(t, t.TempDir(), true)
	m.MaxVolumeDB = f32p(-4.0)
	req := audioReq(m)
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if !strings.Contains(out, "heard via stt") {
		t.Fatalf("output %q lacks the STT hearing after the native error", out)
	}
	if chat, stt := wire.counts(); chat != 1 || stt != 1 {
		t.Fatalf("calls chat=%d stt=%d, want one failed native + one STT", chat, stt)
	}
}

// Ranked picking: a silent session model (rank 0) loses to an audio-capable
// candidate; a session model with catalogue/listing audio support still
// stands; the Settings picker wins over both.
func TestPickNativeModelRankedBeatsLegacySessionModel(t *testing.T) {
	models := []provider.ModelInfo{
		{ID: "silent-model", ProviderID: "audiowiretest", ActiveByDefault: true},
		{ID: "listed-ear", ProviderID: "audiowiretest", SupportsAudio: true, ActiveByDefault: true},
	}
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	t.Cleanup(srv.Close)
	inner, err := provider.NewOpenAICompatibleProvider("audiowiretest", "k", srv.URL, "silent-model", "")
	if err != nil {
		t.Fatal(err)
	}
	p := audioWireProvider{Provider: inner, models: models}
	reg := provider.NewRegistry()
	reg.Register(p)
	lr := &LoopRunner{Registry: reg, DefaultProvider: p}

	req := audioReq(audioTestManifest(t, t.TempDir(), true))
	req.Model = "silent-model"

	// Session model is the silent one: the audio-capable candidate wins.
	model, pid := lr.pickNativeModel(req, AudioPrefsValue{Engine: "auto"})
	if model != "listed-ear" || pid != "audiowiretest" {
		t.Fatalf("pick = (%q,%q), want listed-ear/audiowiretest", model, pid)
	}
	// Session model is audio-capable (rank >= AudioRankCatalogue): it stands.
	req2 := req
	req2.Model = "listed-ear"
	if model, _ := lr.pickNativeModel(req2, AudioPrefsValue{Engine: "auto"}); model != "listed-ear" {
		t.Fatalf("catalogue-ranked session pick = %q, want listed-ear", model)
	}
	// Settings picker wins over both.
	if model, pid := lr.pickNativeModel(req, AudioPrefsValue{Engine: "auto", AudioModel: "silent-model", AudioProvider: "audiowiretest"}); model != "silent-model" || pid != "audiowiretest" {
		t.Fatalf("settings pick = (%q,%q), want silent-model/audiowiretest", model, pid)
	}
}

// STT 404 failover: the first provider 404s its transcription endpoint;
// the second candidate hears the file, and the not-found verdict is
// cached so it is not re-probed next call.
func TestRunAudioSessionTranscription404FailsOver(t *testing.T) {
	bad := &audioWireServer{sttStatus: http.StatusNotFound}
	badSrv := httptest.NewServer(bad.handler())
	defer badSrv.Close()
	good := &audioWireServer{}
	goodSrv := httptest.NewServer(good.handler())
	defer goodSrv.Close()

	// Two providers with distinct ids fronting the two servers: the bad
	// one is the Settings pick (tried first), the good one the fallback.
	badInner, err := provider.NewOpenAICompatibleProvider("badstt", "k", badSrv.URL, "ear-model", "")
	if err != nil {
		t.Fatal(err)
	}
	goodInner, err := provider.NewOpenAICompatibleProvider("goodstt", "k", goodSrv.URL, "ear-model", "")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry()
	reg.Register(badInner)
	reg.Register(goodInner)
	lr := &LoopRunner{Registry: reg, DefaultProvider: goodInner}
	lr.AudioPrefs = func() AudioPrefsValue {
		return AudioPrefsValue{Engine: "auto", TranscriptionProv: "badstt"}
	}

	req := audioReq(audioTestManifest(t, t.TempDir(), false))
	req.ProviderID = "goodstt"
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if !strings.Contains(out, "hello from the transcript") {
		t.Fatalf("output %q lacks the second provider's hearing", out)
	}
	if _, badStt := bad.counts(); badStt > 1 {
		t.Fatalf("bad provider real STT uploads = %d, want at most the one 404ing attempt (probes separated)", badStt)
	}
	if ok, known := reg.TranscriptionEndpointOK("badstt", provider.DefaultTranscriptionModel); !known || ok {
		t.Fatalf("bad provider endpoint verdict = (%v,%v), want cached definitive not-ok", ok, known)
	}
}

// parallelSTT is a Transcriber double that tracks how many uploads are in
// flight at once and answers each chunk from its filename.
type parallelSTT struct {
	delay    time.Duration
	fail     string // filename that errors
	inFlight atomic.Int32
	peak     atomic.Int32
	calls    atomic.Int32
}

func (p *parallelSTT) TranscribeAudio(ctx context.Context, req provider.AudioTranscriptionRequest) (provider.AudioTranscription, error) {
	p.calls.Add(1)
	cur := p.inFlight.Add(1)
	for {
		peak := p.peak.Load()
		if cur <= peak || p.peak.CompareAndSwap(peak, cur) {
			break
		}
	}
	defer p.inFlight.Add(-1)
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return provider.AudioTranscription{}, ctx.Err()
	}
	if req.Filename == p.fail {
		return provider.AudioTranscription{}, fmt.Errorf("boom on %s", req.Filename)
	}
	return provider.AudioTranscription{
		Text:     "heard " + req.Filename,
		Language: "en",
		Segments: []provider.AudioTranscriptionSegment{{Start: 1, End: 2, Text: "heard " + req.Filename}},
	}, nil
}

// audioChunkedManifest lays n prepared chunk files on disk, each 10 s long
// and 10 s apart, the way PrepareAudio's manifest describes a long file.
func audioChunkedManifest(t *testing.T, n int) *tool.AudioManifest {
	t.Helper()
	dir := t.TempDir()
	m := &tool.AudioManifest{Source: "long.wav", DurationSec: float64(n * 10)}
	for i := 0; i < n; i++ {
		path := filepath.Join(dir, fmt.Sprintf("chunk-%06d.wav", i+1))
		if err := os.WriteFile(path, []byte("wav"), 0o644); err != nil {
			t.Fatal(err)
		}
		m.Chunks = append(m.Chunks, tool.AudioChunk{Path: path, StartSec: float64(i * 10), Duration: 10})
	}
	return m
}

// Long recordings are transcribed chunk-parallel: chunks go to the endpoint
// concurrently, bounded by audioTranscribeConcurrency, and the merged
// transcript stays ordered by chunk position whatever order replies land in.
func TestRunTranscriptionAudioParallelChunks(t *testing.T) {
	m := audioChunkedManifest(t, 7)
	stt := &parallelSTT{delay: 60 * time.Millisecond}
	lr := &LoopRunner{}
	res := audioResolution{Engine: audioEngineTranscribe, Model: "gpt-transcribe", ProviderID: "stt", Transcriber: stt}
	req := tool.AudioAnalysisRequest{Title: "long.wav", Duration: "00:01:10", Mode: audioModeTranscribe, Timestamps: "segment", Manifest: m}

	out, err := lr.runTranscriptionAudio(context.Background(), req, res, audioModeTranscribe, "", time.Now())
	if err != nil {
		t.Fatalf("runTranscriptionAudio: %v", err)
	}
	if got := stt.calls.Load(); got != 7 {
		t.Fatalf("stt calls = %d, want one per chunk (7)", got)
	}
	if peak := stt.peak.Load(); peak < 2 || peak > audioTranscribeConcurrency {
		t.Fatalf("peak concurrent uploads = %d, want between 2 and %d", peak, audioTranscribeConcurrency)
	}
	lastPos := -1
	for i := 1; i <= 7; i++ {
		line := fmt.Sprintf("[%s] heard chunk-%06d.wav", videoStampSeconds(float64((i-1)*10+1)), i)
		pos := strings.Index(out, line)
		if pos < 0 {
			t.Fatalf("output lacks %q (chunk out of order or unmerged):\n%s", line, out)
		}
		if pos < lastPos {
			t.Fatalf("chunk %d appears out of order in the transcript:\n%s", i, out)
		}
		lastPos = pos
	}
}

// One failing chunk fails the whole attempt with the chunk's timestamp and
// cause in the error, so the failover ladder can rerun it with the next
// candidate.
func TestRunTranscriptionAudioChunkFailure(t *testing.T) {
	m := audioChunkedManifest(t, 4)
	stt := &parallelSTT{fail: "chunk-000003.wav"}
	lr := &LoopRunner{}
	res := audioResolution{Engine: audioEngineTranscribe, Model: "gpt-transcribe", ProviderID: "stt", Transcriber: stt}
	req := tool.AudioAnalysisRequest{Title: "long.wav", Manifest: m}

	_, err := lr.runTranscriptionAudio(context.Background(), req, res, audioModeTranscribe, "", time.Now())
	if err == nil || !strings.Contains(err.Error(), "00:00:20: boom on chunk-000003.wav") {
		t.Fatalf("error = %v, want the failing chunk's timestamp and cause", err)
	}
}

// wordSTT is a Transcriber double that returns word-level timing when the
// request asks for it, each chunk's words placed relative to its clip so
// the rebase onto the recording is observable.
type wordSTT struct {
	words bool
	asked atomic.Bool
}

func (w *wordSTT) TranscribeAudio(_ context.Context, req provider.AudioTranscriptionRequest) (provider.AudioTranscription, error) {
	if req.WordTimestamps {
		w.asked.Store(true)
	}
	out := provider.AudioTranscription{
		Text:     "heard " + req.Filename,
		Language: "en",
		Segments: []provider.AudioTranscriptionSegment{{Start: 1, End: 2, Text: "heard " + req.Filename}},
	}
	if w.words && req.WordTimestamps {
		out.Words = []provider.AudioTranscriptionWord{
			{Word: "heard", Start: 0.25, End: 0.5},
			{Word: req.Filename, Start: 0.75, End: 1.0},
		}
	}
	return out, nil
}

// timestamps=word asks the transcriber for word granularity, re-bases each
// chunk's words onto the recording and renders one centisecond-stamped
// word per line.
func TestRunTranscriptionAudioWordTimestamps(t *testing.T) {
	m := audioChunkedManifest(t, 2)
	stt := &wordSTT{words: true}
	lr := &LoopRunner{}
	res := audioResolution{Engine: audioEngineTranscribe, Model: "whisper-1", ProviderID: "stt", Transcriber: stt}
	req := tool.AudioAnalysisRequest{Title: "long.wav", Duration: "00:00:20", Mode: audioModeTranscribe, Timestamps: "word", Manifest: m}

	out, err := lr.runTranscriptionAudio(context.Background(), req, res, audioModeTranscribe, "", time.Now())
	if err != nil {
		t.Fatalf("runTranscriptionAudio: %v", err)
	}
	if !stt.asked.Load() {
		t.Fatal("transcriber was not asked for word timestamps")
	}
	for _, line := range []string{
		"[00:00:00.25] heard",
		"[00:00:00.75] chunk-000001.wav",
		"[00:00:10.25] heard",
		"[00:00:10.75] chunk-000002.wav",
	} {
		if !strings.Contains(out, line) {
			t.Fatalf("output lacks %q:\n%s", line, out)
		}
	}
	if strings.Contains(out, "segment timestamps shown") {
		t.Fatalf("word output carries the fallback note:\n%s", out)
	}
	if !strings.Contains(out, "word-level timestamps (one word per line") {
		t.Fatalf("word output footer does not name the delivered granularity:\n%s", out)
	}
}

// A model that returns no words (the granularity was rejected and the
// request retried without it) falls back to segment lines and says so.
func TestRunTranscriptionAudioWordTimestampsFallBackToSegments(t *testing.T) {
	m := audioChunkedManifest(t, 2)
	stt := &wordSTT{words: false}
	lr := &LoopRunner{}
	res := audioResolution{Engine: audioEngineTranscribe, Model: "gpt-4o-transcribe", ProviderID: "stt", Transcriber: stt}
	req := tool.AudioAnalysisRequest{Title: "long.wav", Duration: "00:00:20", Mode: audioModeTranscribe, Timestamps: "word", Manifest: m}

	out, err := lr.runTranscriptionAudio(context.Background(), req, res, audioModeTranscribe, "", time.Now())
	if err != nil {
		t.Fatalf("runTranscriptionAudio: %v", err)
	}
	if !stt.asked.Load() {
		t.Fatal("word granularity was not requested")
	}
	if !strings.Contains(out, "[00:00:01] heard chunk-000001.wav") {
		t.Fatalf("output %q lacks the segment fallback line", out)
	}
	if !strings.Contains(out, "segment timestamps shown") {
		t.Fatalf("output %q lacks the fallback note", out)
	}
	if !strings.Contains(out, "word timestamps requested but not returned") {
		t.Fatalf("output %q does not name the delivered segment granularity in its footer", out)
	}
}

// Word timestamps need the STT endpoint: Settings preferring native does
// not strand the request, and an explicit engine=native ask refuses loudly
// instead of silently swapping.
func TestRunAudioSessionWordTimestampsRouteToTranscription(t *testing.T) {
	wire := &audioWireServer{}
	srv := httptest.NewServer(wire.handler())
	defer srv.Close()
	lr := audioWireRunner(t, srv)
	lr.AudioPrefs = func() AudioPrefsValue {
		return AudioPrefsValue{Engine: "native", AudioModel: "ear-model", AudioProvider: "audiowiretest"}
	}

	req := audioReq(audioTestManifest(t, t.TempDir(), true))
	req.Timestamps = "word"
	out, err := lr.RunAudioSession(context.Background(), req)
	if err != nil {
		t.Fatalf("RunAudioSession: %v", err)
	}
	if chat, stt := wire.counts(); chat != 0 || stt != 1 {
		t.Fatalf("calls chat=%d stt=%d, want transcription only", chat, stt)
	}
	if !strings.Contains(out, "[00:00:02] hello from the transcript") || !strings.Contains(out, "segment timestamps shown") {
		t.Fatalf("output %q lacks the segment fallback and its note", out)
	}

	refused := audioReq(audioTestManifest(t, t.TempDir(), true))
	refused.Engine = "native"
	refused.Timestamps = "word"
	if _, err := lr.RunAudioSession(context.Background(), refused); err == nil ||
		!strings.Contains(err.Error(), "timestamps=word") || !strings.Contains(err.Error(), "engine=transcribe") {
		t.Fatalf("forced native word error = %v, want a refusal naming engine=transcribe", err)
	}
	if chat, stt := wire.counts(); chat != 0 || stt != 1 {
		t.Fatalf("refused word call still hit the wire: chat=%d stt=%d", chat, stt)
	}
}

func TestNormalizeAudioEngine(t *testing.T) {
	cases := map[string]string{"": "auto", "auto": "auto", "NATIVE": "native", " transcribe ": "transcribe", "bogus": "auto"}
	for in, want := range cases {
		if got := normalizeAudioEngine(in); got != want {
			t.Errorf("normalizeAudioEngine(%q) = %q, want %q", in, got, want)
		}
	}
}
