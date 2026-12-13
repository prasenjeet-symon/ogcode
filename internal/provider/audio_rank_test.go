package provider

import (
	"context"
	"reflect"
	"testing"
)

// Audio rank pins: AudioSupportRank names HOW the registry believes a
// model takes native audio (user force-ON > catalogue/listing >
// unsupported) and agrees with ModelSupportsAudioOn at every rank.

func TestAudioSupportRankLadder(t *testing.T) {
	r := NewRegistry()
	r.Register(&fakeProvider{id: "p", models: []ModelInfo{
		{ID: "gpt-4o", ProviderID: "p"},            // catalogue: audio-capable
		{ID: "claude-sonnet-5-5", ProviderID: "p"}, // catalogue: images, no audio
		{ID: "listed-ear", ProviderID: "p", SupportsAudio: true},
		{ID: "plain-model", ProviderID: "p"},
		{ID: "forced-ear", ProviderID: "p"},
	}})

	cases := []struct {
		name  string
		setup func()
		model string
		want  int
	}{
		{"catalogue yes ranks 1", nil, "gpt-4o", AudioRankCatalogue},
		{"catalogue text-only ranks 0", nil, "claude-sonnet-5-5", AudioRankUnsupported},
		{"listing yes ranks 1", nil, "listed-ear", AudioRankCatalogue},
		{"silent model ranks 0", nil, "plain-model", AudioRankUnsupported},
		{"unknown model ranks 0", nil, "no-such-model", AudioRankUnsupported},
		{"user force-ON ranks 2", func() {
			r.SetModelOverride("forced-ear", CustomModelInfo{ProviderID: "p", SupportsAudio: true})
		}, "forced-ear", AudioRankUserForceOn},
	}
	for _, tc := range cases {
		if tc.setup != nil {
			tc.setup()
		}
		if got := r.AudioSupportRank("p", tc.model); got != tc.want {
			t.Errorf("%s: AudioSupportRank(p, %q) = %d, want %d", tc.name, tc.model, got, tc.want)
		}
		// The rank and the boolean must agree: >0 is exactly
		// ModelSupportsAudioOn.
		if got, want := r.AudioSupportRank("p", tc.model) > 0, r.ModelSupportsAudioOn("p", tc.model); got != want {
			t.Errorf("%s: rank>0 = %v but ModelSupportsAudioOn = %v (model %q)", tc.name, got, want, tc.model)
		}
	}

	// Providerless keeps the any-provider, catalogue-authoritative shape.
	if got := r.AudioSupportRank("", "gpt-4o"); got != AudioRankCatalogue {
		t.Errorf("providerless catalogue yes: rank = %d, want %d", got, AudioRankCatalogue)
	}
	if got := r.AudioSupportRank("", "plain-model"); got != AudioRankUnsupported {
		t.Errorf("providerless silent model: rank = %d, want 0", got)
	}
}

func TestRankedAudioModelsOrdering(t *testing.T) {
	r := NewRegistry()
	// Registered out of priority order on purpose: the sort must follow
	// ProviderPriority seats (openai < ollama), never registration order.
	r.Register(&fakeProvider{id: "ollama", models: []ModelInfo{
		{ID: "z-ear", ProviderID: "ollama", SupportsAudio: true},
		{ID: "plain-model", ProviderID: "ollama"},
	}})
	r.Register(&fakeProvider{id: "openai", models: []ModelInfo{
		{ID: "gpt-4o", ProviderID: "openai"}, // catalogue yes → rank 1
		{ID: "a-ear", ProviderID: "openai", SupportsAudio: true},
		{ID: "user-ear", ProviderID: "openai"},
	}})
	r.SetModelOverride("user-ear", CustomModelInfo{ProviderID: "openai", SupportsAudio: true})

	want := []AudioModelCandidate{
		{ModelID: "user-ear", ProviderID: "openai", Rank: AudioRankUserForceOn},
		{ModelID: "a-ear", ProviderID: "openai", Rank: AudioRankCatalogue},
		{ModelID: "gpt-4o", ProviderID: "openai", Rank: AudioRankCatalogue},
		{ModelID: "z-ear", ProviderID: "ollama", Rank: AudioRankCatalogue},
	}
	if got := r.RankedAudioModels(); !reflect.DeepEqual(got, want) {
		t.Errorf("RankedAudioModels:\n got %+v\nwant %+v", got, want)
	}
	// Deterministic across calls (no map-iteration order in the sort).
	if got := r.RankedAudioModels(); !reflect.DeepEqual(got, want) {
		t.Errorf("RankedAudioModels not deterministic:\n got %+v\nwant %+v", got, want)
	}
}

// rankTranscriberStub is a Transcriber for Transcribers() ordering tests.
type rankTranscriberStub struct {
	id     string
	models []ModelInfo
}

func (s *rankTranscriberStub) ID() string          { return s.id }
func (s *rankTranscriberStub) Models() []ModelInfo { return s.models }
func (s *rankTranscriberStub) StreamChat(ctx context.Context, req StreamRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent)
	close(ch)
	return ch, nil
}
func (s *rankTranscriberStub) TranscribeAudio(ctx context.Context, req AudioTranscriptionRequest) (AudioTranscription, error) {
	return AudioTranscription{Text: "ok"}, nil
}

// wrapRankStub embeds a stub as the wrapper probe-test style uses, with a
// real Unwrap so AsTranscriber follows it to the wrapped Transcriber.
type wrapRankStub struct {
	*rankTranscriberStub
}

func (w wrapRankStub) Unwrap() Provider { return w.rankTranscriberStub }

func TestTranscribersPriorityOrder(t *testing.T) {
	r := NewRegistry()
	// Registration order ollama, fake, openai — priority order must win.
	r.Register(&rankTranscriberStub{id: "ollama", models: []ModelInfo{{ID: "llama-ear", ProviderID: "ollama", SupportsAudio: true}}})
	r.Register(&fakeProvider{id: "mid", models: []ModelInfo{{ID: "m-ear", ProviderID: "mid", SupportsAudio: true}}})
	r.Register(wrapRankStub{rankTranscriberStub: &rankTranscriberStub{id: "openai", models: []ModelInfo{{ID: "o-ear", ProviderID: "openai", SupportsAudio: true}}}})

	got := r.Transcribers()
	var ids []string
	for _, p := range got {
		ids = append(ids, p.ID())
	}
	if want := []string{"openai", "ollama"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("Transcribers ids = %v, want %v (priority order, non-transcribers excluded)", ids, want)
	}
	if first := r.FirstTranscriber(); first == nil || first.ID() != "openai" {
		t.Fatalf("FirstTranscriber = %v, want the openai stub", first)
	}
	// The wrapped stub is a Transcriber through AsTranscriber's unwrap.
	if got := AsTranscriber(wrapRankStub{rankTranscriberStub: &rankTranscriberStub{id: "x"}}); got == nil {
		t.Error("AsTranscriber must unwrap to the wrapped Transcriber")
	}
	if got := AsTranscriptionProber(wrapRankStub{rankTranscriberStub: &rankTranscriberStub{id: "x"}}); got != nil {
		t.Error("a plain Transcriber stub must not read as a TranscriptionProber")
	}
}
