package provider

import "testing"

// TestIsAudioRejectionMessage pins the classifier's discipline: capability
// language matches, a bare audio mention (bad clip, size, format) does not.
func TestIsAudioRejectionMessage(t *testing.T) {
	yes := []string{
		"this model does not support audio input",
		"input_audio is not supported for this model",
		"audio modality is not accepted",
		"unsupported modality: audio",
		`{"error":{"message":"audio input is not supported"}}`,
	}
	for _, s := range yes {
		if !IsAudioRejectionMessage(s) {
			t.Errorf("IsAudioRejectionMessage(%q) = false, want true", s)
		}
	}
	no := []string{
		"audio file too large",
		"invalid audio format",
		"audio bytes could not be decoded",
		"401 unauthorized",
		"rate limit exceeded",
		"",
	}
	for _, s := range no {
		if IsAudioRejectionMessage(s) {
			t.Errorf("IsAudioRejectionMessage(%q) = true, want false", s)
		}
	}
}

// TestImageCapableAndAudioCapableGates pins the provider gates: only the
// OpenAI-authored provider renders parts today.
func TestImageCapableAndAudioCapableGates(t *testing.T) {
	if !ImageCapable(NewOpenAIProvider()) || !AudioCapable(NewOpenAIProvider()) {
		t.Fatal("*OpenAIProvider must be image- and audio-capable")
	}
	ap := NewAnthropicProvider()
	if ImageCapable(ap) || AudioCapable(ap) {
		t.Fatal("Anthropic must not report image/audio-capable (its transport refuses parts)")
	}
	if ImageCapable(nil) || AudioCapable(nil) {
		t.Error("nil provider must not be capable")
	}
}
