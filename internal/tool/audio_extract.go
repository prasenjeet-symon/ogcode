package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Audio preparation for analyze_audio: ffprobe proves the file carries an
// audio stream and reads its duration, then ffmpeg normalizes the (windowed)
// stretch to the forms the two engines take — a single compact clip for the
// native engine, 16 kHz mono WAV chunks for transcription. The tool never
// transcribes here; this package only turns "some audio file" into "the
// bytes each engine should hear", with every timestamp re-based to the whole
// recording so a windowed slice still aligns with the full file.

// AudioExtractOptions configures one audio preparation run.
type AudioExtractOptions struct {
	// Path is the source file: an audio container, or a video whose audio
	// track is what gets heard (ffmpeg -vn either way).
	Path string
	// OutDir is the scratch directory the prepared clips land in.
	OutDir string
	// SegmentStart/SegmentEnd bound the stretch to hear, in seconds on the
	// recording's own timeline; SegmentEnd <= SegmentStart means the whole
	// recording.
	SegmentStart float64
	SegmentEnd   float64
	// ChunkSeconds is the transcription chunk length (default
	// audioDefaultChunkSeconds). Chunks overlap by audioChunkOverlap.
	ChunkSeconds float64
	// MaxNativeBytes caps the single native-engine clip: past it the caller
	// falls back to chunked transcription instead of sending a payload the
	// model or gateway refuses. 0 leaves the tool's own cap.
	MaxNativeBytes int64
}

// AudioChunk is one prepared clip: a normalized file on disk plus where it
// sits on the recording's timeline.
type AudioChunk struct {
	Path      string  // prepared clip on disk (WAV for transcription chunks)
	StartSec  float64 // offset on the whole recording's timeline
	Duration  float64 // seconds this clip covers
	Bytes     int64
	FromVideo bool // the source was a video container; its audio track was extracted
}

// AudioManifest is what one preparation produced.
type AudioManifest struct {
	Source      string  `json:"source"`
	DurationSec float64 `json:"durationSec"`
	OffsetSec   float64 `json:"offsetSec"` // window start (0 = whole recording)
	FromVideo   bool    `json:"fromVideo"`
	// Loudness of the windowed audio (volumedetect mean/max peak, dBFS),
	// measured so a "no audio heard" answer can be checked against the
	// file instead of trusted — and so the result header can name the
	// level. Nil when volumedetect could not run: unknown level must
	// never fail a preparation.
	MeanVolumeDB *float64 `json:"meanVolumeDB,omitempty"`
	MaxVolumeDB  *float64 `json:"maxVolumeDB,omitempty"`
	// SampleRate/Channels are the source stream's facts (ffprobe): the
	// native encoder upsamples nothing silently — a mono 16 kHz source
	// stays a small clip, a stereo 44.1 kHz one is passed through as-is.
	SampleRate int          `json:"sampleRate,omitempty"`
	Channels   int          `json:"channels,omitempty"`
	Chunks     []AudioChunk `json:"chunks"`
	// Native is the single compact clip for the native engine, empty when
	// the windowed audio exceeds MaxNativeBytes (the engine is then
	// unusable for this call and auto routing falls back pre-flight).
	Native       AudioChunk `json:"native,omitempty"`
	NativeFormat string     `json:"nativeFormat,omitempty"` // "wav" | "mp3" | "opus" | "m4a"
	NativeOK     bool       `json:"nativeOk"`
	// NativeError records why the native clip was not prepared (a failed
	// encode, bounded) — the failure used to be swallowed, so a routing
	// decision made without native audio left no trace anywhere.
	NativeError  string `json:"nativeError,omitempty"`
	ManifestPath string `json:"manifestPath,omitempty"`
}

const (
	// audioDefaultChunkSeconds bounds one transcription upload well under
	// the endpoint's 25 MB cap at 16 kHz mono WAV (~115 MB/hour → a
	// 10-minute chunk is ~19 MB).
	audioDefaultChunkSeconds = 600
	// audioChunkOverlap is the seam overlap transcription chunks share, so
	// a word cut at a boundary is heard whole by one side or the other and
	// the duplicate lines dedupe on merge.
	audioChunkOverlap = 2.0
	// audioNativeMaxBytes is the single-clip ceiling for the native
	// engine: a compact re-encode past ~16 MB base64-inflates toward the
	// 20 MiB gateway body cap, and no chat host takes an hour of audio in
	// one part. Past it, auto routing hears the file by transcription.
	audioNativeMaxBytes = 16 << 20
	// audioProbeTimeout bounds the ffprobe call.
	audioProbeTimeout = 30 * time.Second
	// audioFFmpegTimeout bounds one ffmpeg normalization.
	audioFFmpegTimeout = 10 * time.Minute
)

// audioProbe is one file's audio facts as ffprobe reports them.
type audioProbe struct {
	Duration float64
	HasAudio bool
	// Codec of the first audio stream, for the video-container check.
	Codec string
	// SampleRate/Channels of the first audio stream.
	SampleRate int
	Channels   int
}

// PrepareAudio probes Path, then writes the windowed audio into opts.OutDir:
// transcription chunks (16 kHz mono WAV, chunked with overlap) and, when it
// fits, one compact native clip. A file with no audio stream, a segment
// starting past the end, or a missing ffmpeg/ffprobe is a clear error —
// never an empty manifest the caller might mistake for silence.
func PrepareAudio(ctx context.Context, opts AudioExtractOptions) (*AudioManifest, error) {
	if opts.Path == "" {
		return nil, errors.New("analyze_audio: path is required")
	}
	if opts.OutDir == "" {
		return nil, errors.New("analyze_audio: outDir is required")
	}
	source, err := filepath.Abs(opts.Path)
	if err != nil {
		source = opts.Path
	}
	if _, err := os.Stat(source); err != nil {
		return nil, fmt.Errorf("read audio %s: %w", source, err)
	}
	ffmpegPath, err := videoBinary("ffmpeg")
	if err != nil {
		return nil, err
	}
	ffprobePath, err := videoBinary("ffprobe")
	if err != nil {
		return nil, err
	}
	pb, err := audioRunProbe(ctx, ffprobePath, source)
	if err != nil {
		return nil, err
	}
	if !pb.HasAudio {
		return nil, fmt.Errorf("%s has no audio stream — analyze_audio hears audio (or a video's audio track); for what a recording shows use analyze_video", source)
	}
	if pb.Duration <= 0 {
		return nil, fmt.Errorf("audio %s reports no duration — there is nothing to hear", source)
	}

	segStart, segEnd := opts.SegmentStart, opts.SegmentEnd
	if segStart < 0 {
		segStart = 0
	}
	if segEnd > segStart {
		if segStart >= pb.Duration {
			return nil, fmt.Errorf("segment starts at %s, past the end of the %s recording",
				videoStamp(segStart), videoStamp(pb.Duration))
		}
		if segEnd > pb.Duration {
			segEnd = pb.Duration
		}
	} else {
		segStart, segEnd = 0, pb.Duration
	}
	window := segEnd - segStart

	chunkSeconds := opts.ChunkSeconds
	if chunkSeconds <= 0 {
		chunkSeconds = audioDefaultChunkSeconds
	}
	maxNative := opts.MaxNativeBytes
	if maxNative <= 0 {
		maxNative = audioNativeMaxBytes
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare audio dir %s: %w", opts.OutDir, err)
	}
	fromVideo := !hasAudioExtension(source)

	// Transcription chunks first — they are the long-file path and the
	// guaranteed-usable output. Each chunk seeks to its own offset, so the
	// overlap is a property of the slicing, not of a second decode.
	var chunks []AudioChunk
	for start := segStart; ; {
		end := start + chunkSeconds
		if end > segEnd {
			end = segEnd
		}
		name := fmt.Sprintf("chunk-%06d.wav", len(chunks)+1)
		dst := filepath.Join(opts.OutDir, name)
		if err := audioRunFFmpegMode(ctx, ffmpegPath, source, dst, start, end-start, "wav", audioFFmpegTranscribe); err != nil {
			return nil, err
		}
		info, err := os.Stat(dst)
		if err != nil {
			return nil, fmt.Errorf("prepared chunk %s: %w", dst, err)
		}
		if info.Size() == 0 {
			return nil, fmt.Errorf("extracting audio from %s produced an empty chunk at %s — the stretch may be silent or undecodable", source, videoStamp(start))
		}
		chunks = append(chunks, AudioChunk{
			Path:      dst,
			StartSec:  start,
			Duration:  end - start,
			Bytes:     info.Size(),
			FromVideo: fromVideo,
		})
		if end >= segEnd {
			break
		}
		start = end - audioChunkOverlap
		if start <= chunks[len(chunks)-1].StartSec {
			start = end // degenerate overlap guard: never loop without advancing
		}
	}

	manifest := &AudioManifest{
		Source:       source,
		DurationSec:  pb.Duration,
		OffsetSec:    segStart,
		FromVideo:    fromVideo,
		SampleRate:   pb.SampleRate,
		Channels:     pb.Channels,
		Chunks:       chunks,
		ManifestPath: filepath.Join(opts.OutDir, "manifest.json"),
	}
	// Loudness of the window, so a "no audio heard" answer can be doubted
	// against the file's own peak and the header can carry the level.
	// Best-effort: a volumedetect failure leaves the fields unset rather
	// than failing a preparation whose chunks are already complete.
	if mean, max, ok := audioDetectLoudness(ctx, ffmpegPath, source, segStart, window); ok {
		manifest.MeanVolumeDB = &mean
		manifest.MaxVolumeDB = &max
	}

	// The native clip: one compact encode of the whole window when it fits
	// the cap. The container follows the source when the hosts take it
	// (mp3/m4a/opus stay compact); anything else — a WAV meeting, a video's
	// track — becomes a low-bitrate mp3, which every documented input_audio
	// host accepts and which keeps ten minutes near 10 MB.
	nativeFormat := "mp3"
	if ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(source), ".")); ext == "mp3" || ext == "m4a" || ext == "ogg" || ext == "opus" {
		nativeFormat = ext
		if nativeFormat == "ogg" {
			nativeFormat = "opus"
		}
	}
	nativePath := filepath.Join(opts.OutDir, "native."+nativeFormat)
	// Stream-copy fast path: a whole-file window whose source already is
	// the native container and fits the cap needs no re-encode — the
	// original bytes are the best quality the model could get, and copying
	// them skips a lossy decode/encode round entirely. A copy failure
	// falls through to the ffmpeg encode below.
	copied := false
	wholeFile := segStart == 0 && segEnd == pb.Duration
	sourceExt := strings.ToLower(strings.TrimPrefix(filepath.Ext(source), "."))
	if wholeFile && sourceExt == nativeFormat {
		if info, serr := os.Stat(source); serr == nil && info.Size() <= maxNative {
			if data, rerr := os.ReadFile(source); rerr == nil && len(data) == int(info.Size()) {
				if werr := os.WriteFile(nativePath, data, 0o644); werr == nil {
					manifest.Native = AudioChunk{
						Path:      nativePath,
						StartSec:  segStart,
						Duration:  window,
						Bytes:     info.Size(),
						FromVideo: fromVideo,
					}
					manifest.NativeFormat = nativeFormat
					manifest.NativeOK = true
					copied = true
				}
			}
		}
	}
	if !copied {
		if err := audioRunFFmpegMode(ctx, ffmpegPath, source, nativePath, segStart, window, nativeFormat, audioFFmpegNative); err == nil {
			if info, serr := os.Stat(nativePath); serr == nil && info.Size() > 0 && info.Size() <= maxNative {
				manifest.Native = AudioChunk{
					Path:      nativePath,
					StartSec:  segStart,
					Duration:  window,
					Bytes:     info.Size(),
					FromVideo: fromVideo,
				}
				manifest.NativeFormat = nativeFormat
				manifest.NativeOK = true
			} else {
				// Too large for one native part: drop the encode rather than
				// leave a misleading clip behind — the manifest's NativeOK
				// false is the routing signal, not the file.
				_ = os.Remove(nativePath)
			}
		} else {
			// A native encode failure does not fail the preparation:
			// transcription chunks are complete, and auto routing simply
			// cannot pick native. Record the reason (bounded) and log it,
			// so a routing decision made without native audio is traceable
			// instead of silent.
			msg := err.Error()
			if len(msg) > 300 {
				msg = msg[:300]
			}
			manifest.NativeError = msg
			slog.Warn("prepare audio: native encode failed; transcription chunks unaffected", "source", source, "format", nativeFormat, "err", err)
		}
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode audio manifest: %w", err)
	}
	if err := os.WriteFile(manifest.ManifestPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("write audio manifest: %w", err)
	}
	return manifest, nil
}

// audioRunProbe reads the first audio stream and the format duration.
// Unlike videoRunProbe it needs no dimensions — audio has none — and it
// reports HasAudio false rather than erroring, so the caller words the
// refusal (naming analyze_video for a silent screencast).
func audioRunProbe(ctx context.Context, ffprobePath, path string) (*audioProbe, error) {
	probeCtx, cancel := context.WithTimeout(ctx, audioProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, ffprobePath,
		"-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream=codec_name,sample_rate,channels:format=duration",
		"-of", "json", path)
	setProcessGroup(cmd)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("probing %s: %w", path, ctx.Err())
		}
		return nil, fmt.Errorf("ffprobe %s failed: %v: %s", path, err, strings.TrimSpace(errOut.String()))
	}
	var report struct {
		Streams []struct {
			CodecName  string `json:"codec_name"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		return nil, fmt.Errorf("parse ffprobe output for %s: %w", path, err)
	}
	pb := &audioProbe{}
	if len(report.Streams) > 0 {
		pb.HasAudio = true
		pb.Codec = report.Streams[0].CodecName
		pb.SampleRate, _ = strconv.Atoi(strings.TrimSpace(report.Streams[0].SampleRate))
		pb.Channels = report.Streams[0].Channels
	}
	pb.Duration, _ = strconv.ParseFloat(strings.TrimSpace(report.Format.Duration), 64)
	return pb, nil
}

// audioFFmpegMode distinguishes the two encodes PrepareAudio makes: the
// native clip the model hears directly (stereo, source-rate — music and
// sung vocals survive it) and the transcription chunks the STT endpoint
// takes (mono 16 kHz WAV — speech recognition wants exactly that, and
// -ac 1 halves the upload). One helper, two shapes, so the seeking and
// the -vn handling cannot drift apart.
type audioFFmpegMode int

const (
	audioFFmpegTranscribe audioFFmpegMode = iota
	audioFFmpegNative
)

// audioRunFFmpeg extracts [start, start+duration) of source's audio track
// into dst in the requested container. -vn drops any video stream, which
// is what lets a video file be heard. In native mode the clip is stereo
// at 44.1 kHz (opus keeps its source rate): the native model is
// reporting on music and singing as well as words, and a mono 16 kHz
// 64k encode throws exactly that away. Transcription mode is unchanged:
// mono 16 kHz WAV.
func audioRunFFmpeg(ctx context.Context, ffmpegPath, source, dst string, start, duration float64, format string) error {
	return audioRunFFmpegMode(ctx, ffmpegPath, source, dst, start, duration, format, audioFFmpegTranscribe)
}

func audioRunFFmpegMode(ctx context.Context, ffmpegPath, source, dst string, start, duration float64, format string, mode audioFFmpegMode) error {
	ffCtx, cancel := context.WithTimeout(ctx, audioFFmpegTimeout)
	defer cancel()
	args := []string{"-y", "-v", "error"}
	if start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(start, 'f', 3, 64))
	}
	args = append(args, "-i", source, "-vn")
	if mode == audioFFmpegNative {
		// Stereo at source-ish rate: the model reports on music and
		// singing, which a mono 16 kHz encode would flatten away.
		args = append(args, "-ac", "2")
		switch format {
		case "opus":
			// No -ar force: opus carries its source rate well, and
			// resampling to 44.1 kHz buys nothing at 64k.
			args = append(args, "-c:a", "libopus", "-b:a", "64k", dst)
		case "m4a":
			args = append(args, "-ar", "44100", "-c:a", "aac", "-b:a", "96k", dst)
		default: // mp3 and anything the hosts name plainly
			args = append(args, "-ar", "44100", "-c:a", "libmp3lame", "-b:a", "128k", dst)
		}
	} else {
		args = append(args, "-ac", "1")
		switch format {
		case "wav":
			args = append(args, "-ar", "16000", dst)
		case "opus":
			args = append(args, "-c:a", "libopus", "-b:a", "32k", dst)
		case "m4a":
			args = append(args, "-c:a", "aac", "-b:a", "32k", dst)
		default: // mp3 and anything the hosts name plainly
			args = append(args, "-c:a", "libmp3lame", "-b:a", "64k", "-ar", "16000", dst)
		}
	}
	if duration > 0 {
		// -to must ride after -i with input seeking: it bounds what is
		// decoded from the seek point.
		args = append(args[:len(args)-1], "-t", strconv.FormatFloat(duration, 'f', 3, 64), dst)
	}
	cmd := exec.CommandContext(ffCtx, ffmpegPath, args...)
	setProcessGroup(cmd)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("extracting audio from %s: %w", source, ctx.Err())
		}
		return fmt.Errorf("ffmpeg extracting audio from %s failed: %v: %s", source, err, strings.TrimSpace(errOut.String()))
	}
	return nil
}

// audioDetectLoudness measures one window's loudness with ffmpeg's
// volumedetect filter and returns the mean and peak (max) levels in
// dBFS. Input seeking mirrors audioRunFFmpegMode, so the measurement
// covers the same stretch the engines hear. Failure leaves ok false —
// loudness is advisory (it gates only whether a "no audio" answer is
// trusted), never a reason to fail a preparation.
func audioDetectLoudness(ctx context.Context, ffmpegPath, source string, start, duration float64) (mean, max float64, ok bool) {
	detectCtx, cancel := context.WithTimeout(ctx, audioFFmpegTimeout)
	defer cancel()
	args := []string{"-nostdin", "-v", "info"}
	if start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(start, 'f', 3, 64))
	}
	args = append(args, "-i", source, "-vn")
	if duration > 0 {
		args = append(args, "-t", strconv.FormatFloat(duration, 'f', 3, 64))
	}
	args = append(args, "-af", "volumedetect", "-f", "null", "-")
	cmd := exec.CommandContext(detectCtx, ffmpegPath, args...)
	setProcessGroup(cmd)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return 0, 0, false
	}
	var meanDB, maxDB *float64
	for _, line := range strings.Split(errOut.String(), "\n") {
		v, isMean := parseVolumedetectLine(line, "mean_volume:")
		if !isMean {
			v, isMean = parseVolumedetectLine(line, "max_volume:")
			if isMean {
				f := v
				maxDB = &f
				continue
			}
		} else {
			f := v
			meanDB = &f
		}
	}
	if meanDB == nil || maxDB == nil {
		return 0, 0, false
	}
	return *meanDB, *maxDB, true
}

// parseVolumedetectLine extracts the dB value following marker in one
// volumedetect stderr line ("mean_volume: -9.0 dB"), reporting false when
// the line does not carry it.
func parseVolumedetectLine(line, marker string) (float64, bool) {
	i := strings.Index(line, marker)
	if i < 0 {
		return 0, false
	}
	rest := strings.TrimSpace(line[i+len(marker):])
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// HasLoudAudio reports whether the measured peak says there plainly is
// audible sound in the window: a peak above -45 dBFS is far above room
// tone, so a "no audio heard" answer about such a file is an engine
// failure to doubt, not a finding to cache. Unmeasured (nil) is not
// loud: the guard against a deaf engine needs evidence, and absence of
// evidence must not block a genuine silence verdict.
func (m *AudioManifest) HasLoudAudio() bool {
	return m != nil && m.MaxVolumeDB != nil && *m.MaxVolumeDB > -45
}

// audioNoAudioClaims are the phrases a deaf engine uses to report that it
// heard nothing. Matching is deliberately conservative — a loud file
// whose transcript merely mentions silence in passing must not be
// branded untrusted — so every phrase is a claim of absence, not a
// mention of quiet.
var audioNoAudioClaims = []string{
	"no audio",
	"no speech",
	"no intelligible",
	"could not hear",
	"cannot hear",
	"can't hear",
	"no sound could be heard",
	"no sound was heard",
	"unable to hear",
	"do not hear",
	"don't hear",
	"there is no audio",
	"audio is silent",
	"recording is silent",
	"no vocals",
}

// AudioResultClaimsNoAudio reports whether text claims there was nothing
// to hear. Empty text is NOT a claim here (callers treat empty
// separately): emptiness is an absence of an answer, this is a wrong
// answer that must not be cached as if it were a hearing.
func AudioResultClaimsNoAudio(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, phrase := range audioNoAudioClaims {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// hasAudioExtension reports whether path's extension names a pure-audio
// container, so a video file's manifest can say its audio track was
// extracted (the tool header names it too). .webm is deliberately absent:
// an audio-only webm reports FromVideo true, which is still true — ffmpeg
// extracted its audio track either way.
func hasAudioExtension(path string) bool {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
	case "mp3", "wav", "m4a", "ogg", "opus", "flac", "aac", "wma", "aif", "aiff", "amr":
		return true
	}
	return false
}

// MergeAudioSegments folds per-chunk transcription segments into one list on
// the whole recording's timeline: each segment is re-based by its chunk's
// start, then seam duplicates — the same words heard at the end of one chunk
// and the start of the next, inside the overlap — are dropped. A segment is
// a seam duplicate when its re-based start falls inside the previous chunk's
// span AND its normalized text matches a kept segment starting within the
// overlap window. Sorting keeps the merged list chronological even when a
// host returns a chunk's segments out of order.
func MergeAudioSegments(chunks []AudioChunk, perChunk [][]AudioSegment) []AudioSegment {
	var merged []AudioSegment
	for i, chunk := range chunks {
		if i >= len(perChunk) {
			break
		}
		for _, seg := range perChunk[i] {
			rebased := AudioSegment{
				Start: seg.Start + chunk.StartSec,
				End:   seg.End + chunk.StartSec,
				Text:  seg.Text,
			}
			if isSeamDuplicate(merged, rebased, chunk.StartSec) {
				continue
			}
			merged = append(merged, rebased)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].Start < merged[j].Start })
	return merged
}

// AudioSegment is one timestamped span of heard speech, on the whole
// recording's timeline after merging. The agent pipeline maps each
// provider transcription segment onto it before merging.
type AudioSegment = audioSegment

type audioSegment struct {
	Start float64
	End   float64
	Text  string
}

// isSeamDuplicate reports whether seg repeats kept speech from the previous
// chunk: its start lies before the current chunk's start + overlap (it was
// already inside the previous chunk's span) and a kept segment with the
// same normalized text starts within the overlap window before it.
func isSeamDuplicate(kept []audioSegment, seg audioSegment, chunkStart float64) bool {
	if chunkStart <= 0 {
		return false
	}
	if seg.Start >= chunkStart+audioChunkOverlap {
		return false
	}
	norm := normalizeSpeechText(seg.Text)
	if norm == "" {
		return true // empty text carries nothing to keep
	}
	for _, k := range kept {
		if k.Start < chunkStart-audioChunkOverlap {
			continue
		}
		if normalizeSpeechText(k.Text) == norm && seg.Start-k.Start <= audioChunkOverlap+1 {
			return true
		}
	}
	return false
}

// normalizeSpeechText folds case and collapses whitespace/punctuation runs
// so a seam repeat transcribed slightly differently still dedupes. It is a
// merge heuristic, not a transcript promise: only exact-normalized repeats
// inside the overlap window drop.
func normalizeSpeechText(s string) string {
	var b strings.Builder
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastSpace = false
		default:
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// AudioMediaType names the MIME type of a prepared clip by its container —
// what a native input_audio part and its format derivation key on.
func AudioMediaType(path string) string {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
	case "wav":
		return "audio/wav"
	case "mp3":
		return "audio/mpeg"
	case "opus", "ogg":
		return "audio/ogg"
	case "m4a":
		return "audio/mp4"
	case "flac":
		return "audio/flac"
	case "aac":
		return "audio/aac"
	default:
		return "audio/wav"
	}
}

// AudioFormat names the container extension of a prepared clip.
func AudioFormat(path string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	if ext == "" {
		return "wav"
	}
	if ext == "ogg" {
		return "opus"
	}
	return ext
}
