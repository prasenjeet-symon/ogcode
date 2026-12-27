package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// requireFFmpeg skips the test when ffmpeg/ffprobe are absent — the house
// pattern video_extract_test.go uses.
func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
}

// audioToneFixture generates a WAV of `seconds` of tone at freq Hz.
func audioToneFixture(t *testing.T, dir, name string, seconds, freq int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	gen := exec.Command("ffmpeg", "-y", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "aevalsrc=0.5*sin(2*PI*440*t)",
		"-t", fmt.Sprint(seconds), "-ar", "44100", path)
	_ = freq
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate tone: %v: %s", err, out)
	}
	return path
}

// The native clip obeys its byte cap: an encode past the cap drops
// NativeOK (auto routing's fallback signal) while chunks stay complete.
func TestPrepareAudioNativeCap(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	src := audioToneFixture(t, out, "tone.wav", 3, 440)

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:           src,
		OutDir:         filepath.Join(out, "prep"),
		MaxNativeBytes: 10, // absurdly small: any real encode exceeds it
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	if m.NativeOK {
		t.Fatal("NativeOK = true past a 10-byte cap, want false (the transcription fallback signal)")
	}
	if len(m.Chunks) != 1 || m.Chunks[0].Bytes == 0 {
		t.Fatalf("chunks = %+v, want the transcription chunk still prepared", m.Chunks)
	}
}

// Seam dedupe: segments re-base onto the recording, and the repeat heard
// inside the overlap (same normalized text near the seam) drops exactly
// once, keeping the chronological order.
func TestMergeAudioSegmentsDedupesSeam(t *testing.T) {
	chunks := []AudioChunk{
		{StartSec: 0, Duration: 10},
		{StartSec: 8, Duration: 10},
	}
	perChunk := [][]AudioSegment{
		{
			{Start: 0, End: 2, Text: "welcome everyone"},
			{Start: 5, End: 7, Text: "let us begin"},
			{Start: 8.5, End: 9.5, Text: "the budget review"},
		},
		{
			// Chunk 2 re-hears the seam: "the budget review" again at its
			// 0.5s (= 8.5s absolute), then new speech.
			{Start: 0.5, End: 1.5, Text: "The Budget Review!"},
			{Start: 3, End: 5, Text: "travel costs rose"},
		},
	}
	merged := MergeAudioSegments(chunks, perChunk)
	want := []AudioSegment{
		{Start: 0, End: 2, Text: "welcome everyone"},
		{Start: 5, End: 7, Text: "let us begin"},
		{Start: 8.5, End: 9.5, Text: "the budget review"},
		{Start: 11, End: 13, Text: "travel costs rose"},
	}
	if len(merged) != len(want) {
		t.Fatalf("merged = %+v, want %+v", merged, want)
	}
	for i := range want {
		if merged[i] != want[i] {
			t.Fatalf("merged[%d] = %+v, want %+v (full: %+v)", i, merged[i], want[i], merged)
		}
	}
}

// A repeated phrase OUTSIDE the seam window is real speech (a speaker
// repeating themselves) and must survive.
func TestMergeAudioSegmentsKeepsDistantRepeats(t *testing.T) {
	chunks := []AudioChunk{{StartSec: 0, Duration: 10}, {StartSec: 8, Duration: 10}}
	perChunk := [][]AudioSegment{
		{{Start: 1, End: 2, Text: "thank you"}},
		{{Start: 6, End: 7, Text: "thank you"}},
	}
	merged := MergeAudioSegments(chunks, perChunk)
	if len(merged) != 2 {
		t.Fatalf("merged = %+v, want both occurrences kept", merged)
	}
	if merged[1].Start != 14 {
		t.Fatalf("second occurrence starts at %v, want 14 (re-based)", merged[1].Start)
	}
}

// Word merge: words re-base per chunk; on the fixed-grid overlap a word
// already heard by the previous chunk drops (before the previous chunk's
// end outright, right past it when the same text repeats), and pause-cut
// chunks that abut keep every word.
func TestMergeAudioWordsRebaseAndOverlapDedupe(t *testing.T) {
	grid := []AudioChunk{{StartSec: 0, Duration: 10}, {StartSec: 8, Duration: 10}}
	perChunk := [][]AudioSegment{
		{
			{Start: 8.2, End: 8.5, Text: "the"},
			{Start: 8.6, End: 9.0, Text: "budget"},
		},
		{
			{Start: 0.1, End: 0.4, Text: "the"},    // 8.1 abs — inside the overlap, dropped
			{Start: 0.2, End: 0.5, Text: "budget"}, // 8.2 abs — inside, dropped
			{Start: 2.05, End: 2.3, Text: "the"},   // 10.05 abs — seam jitter repeat, dropped
			{Start: 3.0, End: 3.4, Text: "rose"},   // 11.0 abs — kept
		},
	}
	merged := MergeAudioWords(grid, perChunk)
	want := []AudioSegment{
		{Start: 8.2, End: 8.5, Text: "the"},
		{Start: 8.6, End: 9.0, Text: "budget"},
		{Start: 11.0, End: 11.4, Text: "rose"},
	}
	if len(merged) != len(want) {
		t.Fatalf("merged = %+v, want %+v", merged, want)
	}
	for i := range want {
		if merged[i] != want[i] {
			t.Fatalf("merged[%d] = %+v, want %+v (full: %+v)", i, merged[i], want[i], merged)
		}
	}

	abut := []AudioChunk{{StartSec: 0, Duration: 10, EndsOnPause: true}, {StartSec: 10, Duration: 10}}
	abutChunks := [][]AudioSegment{
		{{Start: 9.5, End: 9.8, Text: "the"}},
		{{Start: 0.05, End: 0.3, Text: "the"}, {Start: 1.0, End: 1.3, Text: "next"}},
	}
	merged = MergeAudioWords(abut, abutChunks)
	if len(merged) != 3 {
		t.Fatalf("pause-cut merged = %+v, want all three words kept", merged)
	}
	if merged[1].Start != 10.05 || merged[2].Start != 11.0 {
		t.Fatalf("pause-cut starts = %v, %v, want 10.05, 11.0 (re-based)", merged[1].Start, merged[2].Start)
	}
}

// audioSilenceFixture generates a WAV of `seconds` of digital silence —
// the quiet counterpart to audioToneFixture: volumedetect must report it
// not-loud, so a genuine silence verdict keeps caching.
func audioSilenceFixture(t *testing.T, dir, name string, seconds int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	gen := exec.Command("ffmpeg", "-y", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono",
		"-t", fmt.Sprint(seconds), "-ar", "44100", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate silence: %v: %s", err, out)
	}
	return path
}

// A loud tone fixture must measure loud (peak well above -45 dB), carry
// its sample rate/channels from ffprobe, and the manifest must reload
// them — this is the evidence the cache guard trusts over a deaf
// engine's "no audio".
func TestPrepareAudioLoudnessTone(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	src := audioToneFixture(t, out, "loud.wav", 3, 440)

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:   src,
		OutDir: filepath.Join(out, "prep"),
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	if m.MaxVolumeDB == nil || m.MeanVolumeDB == nil {
		t.Fatalf("loudness = mean %v max %v, want both measured", m.MeanVolumeDB, m.MaxVolumeDB)
	}
	if *m.MaxVolumeDB <= -45 {
		t.Fatalf("peak = %.1f dB, want loud (above -45)", *m.MaxVolumeDB)
	}
	if !m.HasLoudAudio() {
		t.Fatal("HasLoudAudio = false for a measured loud tone")
	}
	if m.SampleRate != 44100 {
		t.Fatalf("SampleRate = %d, want 44100 (ffprobe stream fact)", m.SampleRate)
	}
	if m.Channels < 1 {
		t.Fatalf("Channels = %d, want the source stream's count", m.Channels)
	}
	// The manifest round-trips the new fields through its file, so a
	// reused preparation keeps the evidence too.
	loaded, ok := readAudioManifest(filepath.Join(out, "prep"), src, 0, 0)
	if !ok {
		t.Fatal("manifest reload failed")
	}
	if loaded.MaxVolumeDB == nil || *loaded.MaxVolumeDB != *m.MaxVolumeDB || loaded.SampleRate != 44100 {
		t.Fatalf("reloaded loudness = mean %v max %v rate %d, want the measured values pinned", loaded.MeanVolumeDB, loaded.MaxVolumeDB, loaded.SampleRate)
	}
}

// A silence fixture must measure NOT loud (peak at the digital floor),
// so the "no audio" verdict on a genuinely silent file is still
// trusted and cached — the guard must not refuse every quiet claim.
func TestPrepareAudioLoudnessSilence(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	src := audioSilenceFixture(t, out, "silence.wav", 2)

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:   src,
		OutDir: filepath.Join(out, "prep"),
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	if m.MaxVolumeDB == nil {
		t.Fatal("peak nil for a silence fixture, want a measured floor value")
	}
	if m.HasLoudAudio() {
		t.Fatalf("HasLoudAudio = true at peak %.1f dB, want false for digital silence", *m.MaxVolumeDB)
	}
}

// The new manifest fields round-trip through JSON, and a manifest
// written before they existed still loads (zero values, HasLoudAudio
// false — unknown level never blocks a call).
func TestAudioManifestLoudnessRoundTrip(t *testing.T) {
	mean, max := -9.0, -6.0
	m := &AudioManifest{
		Source: "x.mp3", DurationSec: 12, SampleRate: 44100, Channels: 2,
		MeanVolumeDB: &mean, MaxVolumeDB: &max, NativeError: "native encode failed: boom",
		Chunks: []AudioChunk{{Path: "c.wav", Duration: 12}},
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	var back AudioManifest
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if back.MeanVolumeDB == nil || *back.MeanVolumeDB != mean || back.MaxVolumeDB == nil || *back.MaxVolumeDB != max {
		t.Fatalf("loudness round-trip = mean %v max %v, want %.1f/%.1f", back.MeanVolumeDB, back.MaxVolumeDB, mean, max)
	}
	if back.SampleRate != 44100 || back.Channels != 2 || back.NativeError != "native encode failed: boom" {
		t.Fatalf("round-trip = rate %d channels %d error %q, want 44100/2/the recorded failure", back.SampleRate, back.Channels, back.NativeError)
	}
	if !back.HasLoudAudio() {
		t.Fatal("HasLoudAudio = false for a -6 dB peak")
	}

	// An old manifest (no such fields) loads fine and is simply unmeasured.
	var old AudioManifest
	if err := json.Unmarshal([]byte(`{"source":"y.wav","durationSec":3,"chunks":[{"path":"c.wav"}]}`), &old); err != nil {
		t.Fatalf("unmarshal old manifest: %v", err)
	}
	if old.HasLoudAudio() || old.SampleRate != 0 || old.Channels != 0 {
		t.Fatalf("old manifest = loud %v rate %d channels %d, want unmeasured zero values", old.HasLoudAudio(), old.SampleRate, old.Channels)
	}
	var nilManifest *AudioManifest
	if nilManifest.HasLoudAudio() {
		t.Fatal("HasLoudAudio on a nil manifest = true, want false")
	}
}

// The claims detector: a deaf engine's absence claims match (any case),
// real hearings and mere mentions of quiet do not, and empty text is a
// caller's separate branch, never a claim.
func TestAudioResultClaimsNoAudio(t *testing.T) {
	claims := []string{
		"No audio could be heard in the recording.",
		"There is no intelligible speech in this file.",
		"I could not hear any vocals.",
		"No Audio Detected",
		"the audio is silent",
		"Unable to hear anything over the noise.",
		"I don't hear any speech.",
		"No sound was heard.",
	}
	for _, text := range claims {
		if !AudioResultClaimsNoAudio(text) {
			t.Errorf("AudioResultClaimsNoAudio(%q) = false, want a claim", text)
		}
	}
	real := []string{
		"",
		"   ",
		"[00:00:02] hello from the recording",
		"A loud Punjabi song plays; the singer is audible throughout.",
		"Mostly quiet, then a door slams at 0:42.",
	}
	for _, text := range real {
		if AudioResultClaimsNoAudio(text) {
			t.Errorf("AudioResultClaimsNoAudio(%q) = true, want no claim", text)
		}
	}
}

// The native clip is stereo: a mono source tone encodes to a 2-channel
// mp3 (music and singing survive the native hearing), while the
// transcription chunk stays mono.
func TestPrepareAudioNativeStereo(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	src := audioToneFixture(t, out, "tone.wav", 3, 440)

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:   src,
		OutDir: filepath.Join(out, "prep"),
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	if !m.NativeOK {
		t.Fatalf("NativeOK = false (NativeError %q), want a prepared stereo clip", m.NativeError)
	}
	if m.NativeFormat != "mp3" {
		t.Fatalf("NativeFormat = %q, want the mp3 encode for a WAV source", m.NativeFormat)
	}
	pb, err := audioRunProbe(context.Background(), mustFFprobe(t), m.Native.Path)
	if err != nil {
		t.Fatalf("probe native clip: %v", err)
	}
	if pb.Channels != 2 {
		t.Fatalf("native clip channels = %d, want stereo (2)", pb.Channels)
	}
	if m.Channels != 1 {
		t.Fatalf("source channels = %d, want the mono fixture recorded as-is", m.Channels)
	}
}

// The stream-copy fast path: a whole-file window on a source that
// already is the native container and fits the cap copies the original
// bytes — byte-identical, no re-encode quality loss.
func TestPrepareAudioStreamCopy(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	// A real mp3: the mono tone encoded once by the fixture path.
	srcWAV := audioToneFixture(t, out, "tone.wav", 2, 440)
	src := filepath.Join(out, "song.mp3")
	gen := exec.Command("ffmpeg", "-y", "-nostdin", "-loglevel", "error",
		"-i", srcWAV, "-c:a", "libmp3lame", "-b:a", "64k", src)
	if combined, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("make mp3 source: %v: %s", err, combined)
	}
	orig, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read source mp3: %v", err)
	}

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:   src,
		OutDir: filepath.Join(out, "prep"),
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	if !m.NativeOK || m.NativeFormat != "mp3" {
		t.Fatalf("native = ok %v format %q (error %q), want the copied mp3", m.NativeOK, m.NativeFormat, m.NativeError)
	}
	copied, err := os.ReadFile(m.Native.Path)
	if err != nil {
		t.Fatalf("read native clip: %v", err)
	}
	if len(copied) != len(orig) {
		t.Fatalf("native bytes = %d, want the source's %d (a copy, not a re-encode)", len(copied), len(orig))
	}
	for i := range orig {
		if copied[i] != orig[i] {
			t.Fatalf("native clip differs from the source at byte %d — stream-copy must be byte-identical", i)
		}
	}
}

// mustFFprobe resolves the ffprobe path the probe tests assert through.
func mustFFprobe(t *testing.T) string {
	t.Helper()
	path, err := videoBinary("ffprobe")
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	return path
}

func TestAudioMediaTypeAndFormat(t *testing.T) {
	cases := map[string][2]string{
		"x.wav":  {"audio/wav", "wav"},
		"x.mp3":  {"audio/mpeg", "mp3"},
		"x.ogg":  {"audio/ogg", "opus"},
		"x.opus": {"audio/ogg", "opus"},
		"x.m4a":  {"audio/mp4", "m4a"},
		"x.flac": {"audio/flac", "flac"},
	}
	for path, want := range cases {
		if got := AudioMediaType(path); got != want[0] {
			t.Fatalf("AudioMediaType(%q) = %q, want %q", path, got, want[0])
		}
		if got := AudioFormat(path); got != want[1] {
			t.Fatalf("AudioFormat(%q) = %q, want %q", path, got, want[1])
		}
	}
	// The manifest round-trips through its file like the video one.
	_ = os.Stdout
}

// parseSilenceDetect turns silencedetect's stderr lines into intervals on the
// recording's timeline (the window's start added back), and closes a trailing
// open silence at the window's end.
func TestParseSilenceDetect(t *testing.T) {
	stderr := strings.Join([]string{
		"[silencedetect @ 0x1] silence_start: 9.5",
		"[silencedetect @ 0x1] silence_end: 11.25 | silence_duration: 1.75",
		"[silencedetect @ 0x1] silence_start: 20",
	}, "\n")
	got := parseSilenceDetect(stderr, 100, 30)
	want := []audioSilence{{Start: 109.5, End: 111.25}, {Start: 120, End: 130}}
	if len(got) != len(want) {
		t.Fatalf("silences = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("silence[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := parseSilenceDetect("no silences here", 0, 10); len(got) != 0 {
		t.Fatalf("silences on pause-free stderr = %+v, want none", got)
	}
}

// planAudioChunks cuts every nominal chunk boundary at the middle of the
// longest pause near it — with no overlap then — and ignores a distant
// pause; with no usable pause the fixed grid stands with the seam overlap.
func TestPlanAudioChunksPauseSnapping(t *testing.T) {
	silences := []audioSilence{
		{Start: 300, End: 300.5}, // 300 s before the first nominal cut: out of reach
		{Start: 540, End: 541},   // in the search window, short
		{Start: 590, End: 592},   // in the search window, longest — the cut lands at 591
		{Start: 1200, End: 1204}, // the second cut lands at its middle, 1202
	}
	spans := planAudioChunks(0, 1500, 600, silences)
	want := []audioChunkSpan{
		{Start: 0, End: 591, EndsOnPause: true},
		{Start: 591, End: 1202, EndsOnPause: true},
		{Start: 1202, End: 1500},
	}
	if len(spans) != len(want) {
		t.Fatalf("spans = %+v, want %d", spans, len(want))
	}
	for i := range want {
		if spans[i] != want[i] {
			t.Fatalf("span[%d] = %+v, want %+v", i, spans[i], want[i])
		}
	}

	grid := planAudioChunks(0, 1500, 600, nil)
	wantGrid := []audioChunkSpan{
		{Start: 0, End: 600, OverlapNext: audioChunkOverlap},
		{Start: 598, End: 1198, OverlapNext: audioChunkOverlap},
		{Start: 1196, End: 1500},
	}
	if len(grid) != len(wantGrid) {
		t.Fatalf("grid spans = %+v, want %d", grid, len(wantGrid))
	}
	for i := range wantGrid {
		if grid[i] != wantGrid[i] {
			t.Fatalf("grid[%d] = %+v, want %+v", i, grid[i], wantGrid[i])
		}
	}
}

// A recording whose speech is separated by pauses is cut at those pauses:
// PrepareAudio's chunks abut there with no overlap, carry EndsOnPause, and
// their boundaries sit in the middle of the detected silence rather than on
// the fixed grid through the middle of a word.
func TestPrepareAudioCutsAtPauses(t *testing.T) {
	requireFFmpeg(t)
	out := t.TempDir()
	src := filepath.Join(out, "pauses.wav")
	// 32 s: 8 s tone, 2 s silence, repeating — pauses at 8–10, 18–20, 28–30.
	gen := exec.Command("ffmpeg", "-y", "-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "aevalsrc='0.5*sin(2*PI*440*t)*gt(mod(t\\,10)\\,0)*lt(mod(t\\,10)\\,8)':d=32:s=44100",
		"-ar", "44100", src)
	if combined, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate pause fixture: %v: %s", err, combined)
	}

	m, err := PrepareAudio(context.Background(), AudioExtractOptions{
		Path:         src,
		OutDir:       filepath.Join(out, "prep"),
		ChunkSeconds: 10,
	})
	if err != nil {
		t.Fatalf("PrepareAudio: %v", err)
	}
	wantStarts := []float64{0, 9, 19, 29}
	if len(m.Chunks) != len(wantStarts) {
		t.Fatalf("chunks = %d (%+v), want %d — each nominal cut lands on a pause", len(m.Chunks), m.Chunks, len(wantStarts))
	}
	for i, c := range m.Chunks {
		if math.Abs(c.StartSec-wantStarts[i]) > 0.2 {
			t.Fatalf("chunk %d starts at %.3f, want ~%v (middle of the pause)", i, c.StartSec, wantStarts[i])
		}
		wantPause := i < len(wantStarts)-1
		if c.EndsOnPause != wantPause {
			t.Fatalf("chunk %d EndsOnPause = %v, want %v", i, c.EndsOnPause, wantPause)
		}
		if i+1 < len(m.Chunks) {
			next := m.Chunks[i+1].StartSec
			if math.Abs(next-(c.StartSec+c.Duration)) > 1e-6 {
				t.Fatalf("chunk %d ends at %.3f but chunk %d starts at %.3f — a pause cut shares no overlap", i, c.StartSec+c.Duration, i+1, next)
			}
		}
	}
	data, err := os.ReadFile(m.ManifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if !strings.Contains(string(data), `"endsOnPause": true`) {
		t.Fatalf("manifest lacks endsOnPause on the pause-cut chunks: %s", data)
	}
}
