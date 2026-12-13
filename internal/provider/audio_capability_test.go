package provider

import "testing"

// TestModelSupportsAudioPrecedence pins the flag's resolution order:
// catalogue/listing answer, a user force-ON wins outright, and the image
// flag never leaks into it.
func TestModelSupportsAudioPrecedence(t *testing.T) {
	r := NewRegistry()
	r.Register(&fakeProvider{id: "p", models: []ModelInfo{
		{ID: "gpt-4o", ProviderID: "p"},            // catalogue: audio-capable
		{ID: "gemini-3.8-flash", ProviderID: "p"},  // catalogue: audio-capable
		{ID: "claude-sonnet-5-5", ProviderID: "p"}, // catalogue: images, no audio
		{ID: "listed-ear", ProviderID: "p", SupportsAudio: true},
		{ID: "plain-model", ProviderID: "p"},
	}})
	for id, want := range map[string]bool{
		"gpt-4o":            true,
		"gemini-3.8-flash":  true,
		"claude-sonnet-5-5": false, // vision does not imply audio
		"listed-ear":        true,  // the listing's own flag
		"plain-model":       false,
		"unknown-model":     false,
	} {
		if got := r.ModelSupportsAudio(id); got != want {
			t.Errorf("ModelSupportsAudio(%q) = %v, want %v", id, got, want)
		}
	}
	// A user force-ON wins over a silent listing.
	r.SetModelOverride("plain-model", CustomModelInfo{ProviderID: "p", SupportsAudio: true})
	if !r.ModelSupportsAudio("plain-model") {
		t.Error("user force-ON must win")
	}
	if !r.ModelSupportsAudioOn("p", "plain-model") {
		t.Error("ModelSupportsAudioOn must honour the force-ON")
	}
	// Clearing the override clears the audio flag with it (the zero-check
	// learned the field, so nothing audio-shaped lingers behind).
	r.SetModelOverride("plain-model", CustomModelInfo{ProviderID: "p"})
	if r.ModelSupportsAudio("plain-model") {
		t.Error("a cleared override must not leave audio support behind")
	}
}

// TestIsTranscriptionModel pins the disjointness: transcription ids are
// recognised as such and never report native audio support.
func TestIsTranscriptionModel(t *testing.T) {
	for _, id := range []string{"whisper-1", "gpt-transcribe", "gpt-4o-transcribe", "openai/whisper-1"} {
		if !IsTranscriptionModel(id) {
			t.Errorf("IsTranscriptionModel(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"gpt-4o", "gpt-4o-mini", "whisper", ""} {
		if IsTranscriptionModel(id) {
			t.Errorf("IsTranscriptionModel(%q) = true, want false", id)
		}
	}
	r := NewRegistry()
	if r.ModelSupportsAudio("whisper-1") {
		t.Error("a transcription model must never report native audio support")
	}
}
