package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// audioRunCounter stands in for agent.LoopRunner.RunAudioSession: it counts
// invocations and records the request, so a cache hit (Run never called) is
// distinguishable from a real hearing, mirroring videoRunCounter.
type audioRunCounter struct {
	mu      sync.Mutex
	calls   int
	lastReq AudioAnalysisRequest
	err     error
}

func (c *audioRunCounter) run(_ context.Context, req AudioAnalysisRequest) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.lastReq = req
	if c.err != nil {
		return "", c.err
	}
	return "[00:00:02] hello from the recording", nil
}

func (c *audioRunCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *audioRunCounter) request() AudioAnalysisRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastReq
}

// audioTestPrepare writes a small prepared manifest into opts.OutDir, so the
// tool's own logic — modes, cache, segment forwarding — is exercised
// without ffmpeg. It counts its calls so manifest reuse is observable.
func audioTestPrepare(t *testing.T, calls *int) func(context.Context, AudioExtractOptions) (*AudioManifest, error) {
	t.Helper()
	return func(_ context.Context, opts AudioExtractOptions) (*AudioManifest, error) {
		*calls++
		if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
			return nil, err
		}
		chunkPath := filepath.Join(opts.OutDir, "chunk-000001.wav")
		if err := os.WriteFile(chunkPath, []byte("wav-bytes"), 0o644); err != nil {
			return nil, err
		}
		offset := opts.SegmentStart
		if opts.SegmentEnd <= opts.SegmentStart {
			offset = 0
		}
		m := &AudioManifest{
			Source:      opts.Path,
			DurationSec: 125,
			OffsetSec:   offset,
			Chunks: []AudioChunk{{
				Path:     chunkPath,
				StartSec: offset,
				Duration: 10,
				Bytes:    9,
			}},
			ManifestPath: filepath.Join(opts.OutDir, "manifest.json"),
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(m.ManifestPath, data, 0o644); err != nil {
			return nil, err
		}
		return m, nil
	}
}

func audioTestFile(t *testing.T) (name, dir string) {
	t.Helper()
	dir = t.TempDir()
	name = "meeting.mp3"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("not really audio"), 0o644); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	return name, dir
}

func audioTestArgs(t *testing.T, fields map[string]any) json.RawMessage {
	t.Helper()
	args, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return args
}

func TestAnalyzeAudioToolSchemaRequiresPath(t *testing.T) {
	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(AnalyzeAudioTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	if !slices.Contains(schema.Required, "path") {
		t.Fatalf("required = %v, want path", schema.Required)
	}
	if got := schema.Properties["mode"].Enum; !slices.Equal(got, []string{"transcribe", "answer"}) {
		t.Fatalf("mode enum = %v", got)
	}
	if got := schema.Properties["engine"].Enum; !slices.Equal(got, []string{"auto", "native", "transcribe"}) {
		t.Fatalf("engine enum = %v", got)
	}
	if got := schema.Properties["effort"].Enum; !slices.Equal(got, []string{"low", "medium", "high"}) {
		t.Fatalf("effort enum = %v", got)
	}
	for _, name := range []string{"question", "language", "segment", "timestamps", "fresh"} {
		if _, ok := schema.Properties[name]; !ok {
			t.Fatalf("schema is missing the %q property", name)
		}
	}
}

func TestAnalyzeAudioToolBlankPath(t *testing.T) {
	tool := AnalyzeAudioTool{Run: (&audioRunCounter{}).run}
	res, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": ""}), Context{SessionDir: t.TempDir()})
	if err != nil {
		t.Fatalf("blank path: %v", err)
	}
	if res.Output != "path is required" {
		t.Fatalf("output = %q, want the path hint", res.Output)
	}
}

func TestAnalyzeAudioToolMissingFile(t *testing.T) {
	tool := AnalyzeAudioTool{Run: (&audioRunCounter{}).run}
	_, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": "missing.mp3"}), Context{SessionDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "read audio") {
		t.Fatalf("error = %v, want a read failure naming the audio", err)
	}
}

func TestAnalyzeAudioToolRejectsUnknownModeEngineEffortTimestamps(t *testing.T) {
	name, dir := videoTestFile(t)
	tool := AnalyzeAudioTool{Run: (&audioRunCounter{}).run}
	for _, fields := range []map[string]any{
		{"path": name, "mode": "summarize"},
		{"path": name, "engine": "local"},
		{"path": name, "effort": "extreme"},
		{"path": name, "timestamps": "words"},
		{"path": name, "segment": "10-5"},
	} {
		if _, err := tool.Execute(context.Background(), audioTestArgs(t, fields), Context{SessionDir: dir}); err == nil {
			t.Fatalf("args %v were accepted, want a refusal", fields)
		}
	}
}

// The analyze_image cache lesson, applied to audio: an answer with no
// question runs a transcription, a question offered to transcribe is
// ignored, and both share one cache entry — the key is built from the
// effective mode, never the raw ask.
func TestAnalyzeAudioToolModeNormalizationSharesCache(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir, Model: "m", Provider: "p"}

	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "mode": "answer", "question": "  "}), ctx); err != nil {
		t.Fatalf("blank answer: %v", err)
	}
	if req := run.request(); req.Mode != analyzeAudioModeTranscribe || req.Question != "" {
		t.Fatalf("blank answer ran mode %q question %q, want transcribe with no question", req.Mode, req.Question)
	}
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "mode": "transcribe", "question": "what was decided?"}), ctx); err != nil {
		t.Fatalf("transcribe with question: %v", err)
	}
	if got := run.count(); got != 1 {
		t.Fatalf("run calls = %d, want 1 (the blank-answer transcription and the plain transcription share a cache entry)", got)
	}
}

// The cache key carries mode, question (answer only), engine, language,
// timestamps, segment and effort: a second identical call never runs the
// pipeline, fresh=true bypasses, and any key change misses.
func TestAnalyzeAudioToolCachesByIdentityAndKeys(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir, Model: "m", Provider: "p"}
	base := map[string]any{"path": name, "mode": "answer", "question": "what was decided?"}

	res, err := tool.Execute(context.Background(), audioTestArgs(t, base), ctx)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if res.Metadata["analyzeAudioCached"] != false {
		t.Fatalf("first call metadata = %v, want a fresh analysis", res.Metadata)
	}
	res, err = tool.Execute(context.Background(), audioTestArgs(t, base), ctx)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if got := run.count(); got != 1 {
		t.Fatalf("run calls = %d, want 1 (second call served from cache)", got)
	}
	if res.Metadata["analyzeAudioCached"] != true {
		t.Fatalf("second call metadata = %v, want cached", res.Metadata)
	}
	if !strings.Contains(res.Output, "pass fresh=true") {
		t.Fatalf("cached output %q lacks the fresh=true footer", res.Output)
	}

	fresh := map[string]any{"path": name, "mode": "answer", "question": "what was decided?", "fresh": true}
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, fresh), ctx); err != nil {
		t.Fatalf("fresh call: %v", err)
	}
	if got := run.count(); got != 2 {
		t.Fatalf("run calls after fresh = %d, want 2", got)
	}

	// Each key part changing must miss: engine, language, question, segment.
	variants := []map[string]any{
		{"path": name, "mode": "answer", "question": "what was decided?", "engine": "native"},
		{"path": name, "mode": "answer", "question": "what was decided?", "language": "en"},
		{"path": name, "mode": "answer", "question": "who attended?"},
		{"path": name, "mode": "answer", "question": "what was decided?", "segment": "00:10-00:20"},
		{"path": name, "mode": "answer", "question": "what was decided?", "effort": "high"},
	}
	for i, v := range variants {
		if _, err := tool.Execute(context.Background(), audioTestArgs(t, v), ctx); err != nil {
			t.Fatalf("variant %d: %v", i, err)
		}
		if got := run.count(); got != 3+i {
			t.Fatalf("variant %d: run calls = %d, want %d (key change must miss)", i, got, 3+i)
		}
	}
	// timestamps shape a transcript, so in answer mode they leave the key:
	// the same answer with timestamps=none still hits the cached answer.
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "mode": "answer", "question": "what was decided?", "timestamps": "none"}), ctx); err != nil {
		t.Fatalf("timestamps variant: %v", err)
	}
	if got, want := run.count(), 2+len(variants); got != want {
		t.Fatalf("run calls after timestamps variant = %d, want %d (answer mode ignores timestamps)", got, want)
	}
}

// A segment forwards to PrepareAudio and labels the pipeline request; the
// same window on a second call reuses the prepared manifest (Prepare runs
// once per window).
func TestAnalyzeAudioToolForwardsSegment(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares)}
	ctx := Context{SessionDir: dir}

	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "segment": "04:10-04:40"}), ctx); err != nil {
		t.Fatalf("segment call: %v", err)
	}
	req := run.request()
	if req.Segment != "00:04:10–00:04:40" {
		t.Fatalf("segment label = %q, want the window label", req.Segment)
	}
	if req.Manifest == nil || req.Manifest.OffsetSec != 250 {
		t.Fatalf("manifest offset = %v, want 250", req.Manifest)
	}
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "segment": "04:10-04:40"}), ctx); err != nil {
		t.Fatalf("second segment call: %v", err)
	}
	if prepares != 1 {
		t.Fatalf("prepares = %d, want 1 (manifest reused for the same window)", prepares)
	}
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{"path": name, "segment": "05:00-05:30"}), ctx); err != nil {
		t.Fatalf("other window: %v", err)
	}
	if prepares != 2 {
		t.Fatalf("prepares after a different window = %d, want 2", prepares)
	}
}

// Engine ask, language and timestamps reach the pipeline request verbatim.
func TestAnalyzeAudioToolForwardsEngineLanguageTimestamps(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares)}

	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{
		"path": name, "engine": "transcribe", "language": "EN", "timestamps": "none",
	}), Context{SessionDir: dir}); err != nil {
		t.Fatalf("call: %v", err)
	}
	req := run.request()
	if req.Engine != "transcribe" || req.Language != "en" || req.Timestamps != "none" {
		t.Fatalf("request = engine %q language %q timestamps %q, want transcribe/en/none", req.Engine, req.Language, req.Timestamps)
	}
}

// timestamps=word is accepted and reaches the pipeline request verbatim.
func TestAnalyzeAudioToolAcceptsWordTimestamps(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares)}
	if _, err := tool.Execute(context.Background(), audioTestArgs(t, map[string]any{
		"path": name, "timestamps": "word",
	}), Context{SessionDir: dir}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if req := run.request(); req.Timestamps != "word" {
		t.Fatalf("timestamps = %q, want word", req.Timestamps)
	}
}

// ResolvePrefs feeds the cache key: switching the configured audio model
// must not resurrect the old model's cached words.
func TestAnalyzeAudioToolPrefsKeyTheCache(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{}
	prepares := 0
	model := "ear-v1"
	tool := AnalyzeAudioTool{
		Run:     run.run,
		Prepare: audioTestPrepare(t, &prepares),
		Cache:   deepSearchTestCache(t),
		ResolvePrefs: func(_, _ string) AudioPrefsValue {
			return AudioPrefsValue{Engine: "auto", AudioModel: model, AudioProvider: "p"}
		},
	}
	ctx := Context{SessionDir: dir}
	args := audioTestArgs(t, map[string]any{"path": name})

	if _, err := tool.Execute(context.Background(), args, ctx); err != nil {
		t.Fatalf("first: %v", err)
	}
	if prefs := run.request().AudioPrefs; prefs.AudioModel != "ear-v1" {
		t.Fatalf("request prefs = %+v, want the resolved audio model", prefs)
	}
	if _, err := tool.Execute(context.Background(), args, ctx); err != nil {
		t.Fatalf("second: %v", err)
	}
	if got := run.count(); got != 1 {
		t.Fatalf("run calls = %d, want 1 (cached)", got)
	}
	model = "ear-v2"
	if _, err := tool.Execute(context.Background(), args, ctx); err != nil {
		t.Fatalf("after switch: %v", err)
	}
	if got := run.count(); got != 2 {
		t.Fatalf("run calls after model switch = %d, want 2 (prefs ride the key)", got)
	}
}

// audioTestPrepareLoud wraps audioTestPrepare with a measured loud peak,
// standing in for a real preparation of a loud file — the evidence a
// "no audio" claim is judged against. The peak is pinned into the
// manifest file too, not just the returned struct: the tool reuses a
// previous preparation's manifest on the next call, and that reused
// copy must carry the same measured loudness.
func audioTestPrepareLoud(t *testing.T, calls *int, peak float64) func(context.Context, AudioExtractOptions) (*AudioManifest, error) {
	t.Helper()
	base := audioTestPrepare(t, calls)
	return func(ctx context.Context, opts AudioExtractOptions) (*AudioManifest, error) {
		m, err := base(ctx, opts)
		if err != nil {
			return nil, err
		}
		mean := peak - 3
		m.MeanVolumeDB = &mean
		m.MaxVolumeDB = &peak
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(m.ManifestPath, data, 0o644); err != nil {
			return nil, err
		}
		return m, nil
	}
}

// audioRunDeaf counts invocations and answers as a deaf engine does:
// "no audio heard" about a file whose measured peak proves sound exists.
type audioRunDeaf struct {
	calls int
}

func (c *audioRunDeaf) run(_ context.Context, _ AudioAnalysisRequest) (string, error) {
	c.calls++
	return "No audio could be heard in this recording; there is no speech.", nil
}

// The cache guard: a loud file + a "no audio" claim is a deaf engine,
// not a finding. The answer is refused as untrusted (naming the peak
// and the fix), never cached, and the next call hears it again — so a
// different engine or fresh=true can still produce the real hearing.
func TestAnalyzeAudioToolLoudClaimNotCached(t *testing.T) {
	name, dir := audioTestFile(t)
	deaf := &audioRunDeaf{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: deaf.run, Prepare: audioTestPrepareLoud(t, &prepares, -6.0), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir, Model: "m", Provider: "p"}
	args := audioTestArgs(t, map[string]any{"path": name})

	for i := 0; i < 2; i++ {
		res, err := tool.Execute(context.Background(), args, ctx)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		for _, want := range []string{"loud", "-6.0 dB", "not trusted", "not cached", "engine=transcribe", "fresh=true"} {
			if !strings.Contains(res.Output, want) {
				t.Fatalf("call %d output %q lacks %q (the refusal must name the peak and the fix)", i, res.Output, want)
			}
		}
		if res.Metadata["analyzeAudioCached"] != false {
			t.Fatalf("call %d metadata = %v, want a fresh (refused) hearing", i, res.Metadata)
		}
	}
	if deaf.calls != 2 {
		t.Fatalf("run calls = %d, want 2 (a loud no-audio claim is never cached)", deaf.calls)
	}
}

// An empty hearing is never cached either (loud or not): the next call
// runs the pipeline again instead of replaying "nothing heard" for the
// cache's whole life.
func TestAnalyzeAudioToolEmptyNotCached(t *testing.T) {
	name, dir := audioTestFile(t)
	calls := 0
	run := func(_ context.Context, _ AudioAnalysisRequest) (string, error) {
		calls++
		return "  ", nil
	}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run, Prepare: audioTestPrepare(t, &prepares), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir}
	args := audioTestArgs(t, map[string]any{"path": name})

	for i := 0; i < 2; i++ {
		res, err := tool.Execute(context.Background(), args, ctx)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if res.Output != fmt.Sprintf("No speech could be heard in %s.", name) {
			t.Fatalf("call %d output = %q, want the empty-hearing line", i, res.Output)
		}
	}
	if calls != 2 {
		t.Fatalf("run calls = %d, want 2 (empty hearings are never cached)", calls)
	}
}

// The guard needs both halves: a "no audio" claim about a QUIET file
// (measured peak at the floor) is a believable silence verdict and
// caches normally — only loud claims are refused.
func TestAnalyzeAudioToolQuietClaimCaches(t *testing.T) {
	name, dir := audioTestFile(t)
	deaf := &audioRunDeaf{}
	prepares := 0
	tool := AnalyzeAudioTool{Run: deaf.run, Prepare: audioTestPrepareLoud(t, &prepares, -91.0), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir}
	args := audioTestArgs(t, map[string]any{"path": name})

	if _, err := tool.Execute(context.Background(), args, ctx); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, err := tool.Execute(context.Background(), args, ctx); err != nil {
		t.Fatalf("second call: %v", err)
	}
	if deaf.calls != 1 {
		t.Fatalf("run calls = %d, want 1 (a quiet file's silence verdict caches)", deaf.calls)
	}
}

// A pipeline error propagates as a tool error and is never cached: the next
// call runs the pipeline again.
func TestAnalyzeAudioToolPropagatesRunnerError(t *testing.T) {
	name, dir := audioTestFile(t)
	run := &audioRunCounter{err: fmt.Errorf("no provider can hear this")}
	prepares := 0
	tool := AnalyzeAudioTool{Run: run.run, Prepare: audioTestPrepare(t, &prepares), Cache: deepSearchTestCache(t)}
	ctx := Context{SessionDir: dir}
	args := audioTestArgs(t, map[string]any{"path": name})

	for i := 0; i < 2; i++ {
		_, err := tool.Execute(context.Background(), args, ctx)
		if err == nil || !strings.Contains(err.Error(), "no provider can hear this") {
			t.Fatalf("call %d error = %v, want the runner's refusal", i, err)
		}
	}
	if got := run.count(); got != 2 {
		t.Fatalf("run calls = %d, want 2 (errors are never cached)", got)
	}
}
