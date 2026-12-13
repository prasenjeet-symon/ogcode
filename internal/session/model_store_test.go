package session

import (
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// newCapabilityDB opens a throwaway database with the migrations applied — the
// model_capability table must exist for every case below.
func newCapabilityDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "ogcode.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// TestGetSetModelCapability_RoundTripsContextWindow pins the new column: the
// window learned from an overflow error survives a write and a read, including
// the "no record existed yet" insert path LearnModelContextWindow takes.
func TestGetSetModelCapability_RoundTripsContextWindow(t *testing.T) {
	database := newCapabilityDB(t)

	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: true, ProbedAt: 10, ContextWindow: 131072,
	}); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, ok, err := GetModelCapability(database, "m")
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.ContextWindow != 131072 || !got.SupportsImages || got.ProbedAt != 10 {
		t.Errorf("round trip = %+v, want window 131072, images, probedAt 10", got)
	}

	// Absent model → ok=false, zero record.
	if _, ok, err := GetModelCapability(database, "missing"); err != nil || ok {
		t.Errorf("missing model: ok=%v err=%v, want false/nil", ok, err)
	}
}

// TestSetModelCapability_MergesLearnedWindow pins why the upsert is a merge and
// not an INSERT OR REPLACE: the image probe always writes ContextWindow 0, and
// a replace would erase a window the loop learned from an overflow error
// between probes. The image fields, meanwhile, stay authoritative from the
// incoming record — each probe re-decides them.
func TestSetModelCapability_MergesLearnedWindow(t *testing.T) {
	database := newCapabilityDB(t)

	// Seed a learned window via a capability write that carries it (the real
	// probe shape: ImagesProbed set with the verdict).
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: true, ImagesProbed: true, ProbedAt: 10, ContextWindow: 131072,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// An image-probe-shaped write: window 0, fresh image verdict. The learned
	// window must survive; the image fields must NOT. (A write without
	// ImagesProbed carries no image verdict and leaves the stored one alone —
	// that is the per-modality merge pinned in TestSetModelCapability_MergesPerModality.)
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: false, ImagesProbed: true, ProbedAt: 20, ContextWindow: 0,
	}); err != nil {
		t.Fatalf("image-probe write: %v", err)
	}
	got, ok, _ := GetModelCapability(database, "m")
	if !ok {
		t.Fatal("record vanished")
	}
	if got.ContextWindow != 131072 {
		t.Errorf("ContextWindow = %d, want 131072 (learned window must survive a ContextWindow-0 write)", got.ContextWindow)
	}
	if got.SupportsImages || got.ProbedAt != 20 {
		t.Errorf("image fields = %+v, want overwritten from the incoming record", got)
	}

	// An explicit positive window in the write overwrites the stored one.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: false, ImagesProbed: true, ProbedAt: 30, ContextWindow: 200000,
	}); err != nil {
		t.Fatalf("explicit write: %v", err)
	}
	if got, _, _ := GetModelCapability(database, "m"); got.ContextWindow != 200000 {
		t.Errorf("ContextWindow = %d, want 200000 (explicit positive wins)", got.ContextWindow)
	}
}

// TestLearnModelContextWindow covers the learning helper: inserts when no
// record exists, preserves everything else when one does, and ignores
// nothing-to-learn values.
func TestLearnModelContextWindow(t *testing.T) {
	database := newCapabilityDB(t)

	// No record yet → created with just the window.
	if err := LearnModelContextWindow(database, "new-model", 1048576); err != nil {
		t.Fatalf("learn: %v", err)
	}
	got, ok, _ := GetModelCapability(database, "new-model")
	if !ok {
		t.Fatal("learn did not create a record")
	}
	if got.ContextWindow != 1048576 || got.SupportsImages || got.ProbedAt == 0 {
		t.Errorf("learned record = %+v, want window 1048576, no image claim, probedAt set", got)
	}

	// Existing record with an image verdict → image fields preserved.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "known-model", SupportsImages: true, ImagesProbed: true, ProbedAt: 5,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := LearnModelContextWindow(database, "known-model", 262144); err != nil {
		t.Fatalf("learn: %v", err)
	}
	got, ok, _ = GetModelCapability(database, "known-model")
	if !ok {
		t.Fatal("record vanished")
	}
	if got.ContextWindow != 262144 || !got.SupportsImages || got.ProbedAt <= 5 {
		t.Errorf("after learn = %+v, want window 262144 with image verdict kept and probedAt advanced (learning refreshes the record's freshness)", got)
	}

	// Learning again moves the window (a later, better figure wins).
	if err := LearnModelContextWindow(database, "known-model", 131072); err != nil {
		t.Fatalf("relearn: %v", err)
	}
	if got, _, _ = GetModelCapability(database, "known-model"); got.ContextWindow != 131072 {
		t.Errorf("relearned ContextWindow = %d, want 131072", got.ContextWindow)
	}

	// Nothing parsed (window ≤ 0) is a no-op — it must not create a record
	// with a zero window nor clear an existing one.
	if err := LearnModelContextWindow(database, "untouched-model", 0); err != nil {
		t.Fatalf("learn 0: %v", err)
	}
	if _, ok, _ := GetModelCapability(database, "untouched-model"); ok {
		t.Error("learning 0 created a record")
	}
	if err := LearnModelContextWindow(database, "known-model", -5); err != nil {
		t.Fatalf("learn -5: %v", err)
	}
	if got, _, _ = GetModelCapability(database, "known-model"); got.ContextWindow != 131072 {
		t.Errorf("ContextWindow after learn(-5) = %d, want unchanged 131072", got.ContextWindow)
	}
}

// TestDeleteModelCapability_DropsLearnedWindow pins the manual-refresh
// semantics: clearing a model's capability forgets everything derived about it
// — image verdict AND learned window — so the next run re-derives both.
func TestDeleteModelCapability_DropsLearnedWindow(t *testing.T) {
	database := newCapabilityDB(t)

	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: true, ProbedAt: 10, ContextWindow: 65536,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := DeleteModelCapability(database, "m"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok, _ := GetModelCapability(database, "m"); ok {
		t.Fatal("record survived delete")
	}
}

// TestSetModelCapability_MergesPerModality pins migration 095's merge: an
// audio-probe write (the background sweep's shape — SupportsImages false by
// zero value, ImagesProbed false) must not erase a probed image verdict, and
// an image-probe write must not erase the audio one. Each modality's fields
// ride only when that modality was actually probed.
func TestSetModelCapability_MergesPerModality(t *testing.T) {
	database := newCapabilityDB(t)

	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", ProviderID: "p", SupportsImages: true, ImagesProbed: true, ProbedAt: 10,
	}); err != nil {
		t.Fatalf("image probe write: %v", err)
	}
	// Audio sweep write: no image fields carried. The image verdict survives.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsAudio: true, AudioProbedAt: 20,
	}); err != nil {
		t.Fatalf("audio probe write: %v", err)
	}
	got, ok, _ := GetModelCapability(database, "m")
	if !ok {
		t.Fatal("record vanished")
	}
	if !got.ImagesProbed || !got.SupportsImages || got.ProbedAt != 10 {
		t.Errorf("after audio write = %+v, want the image verdict intact (probed, true, at 10)", got)
	}
	if !got.SupportsAudio || got.AudioProbedAt != 20 {
		t.Errorf("audio verdict = %+v, want probed true at 20", got)
	}
	if got.ProviderID != "p" {
		t.Errorf("provider provenance = %q, want p (first non-empty wins)", got.ProviderID)
	}

	// An image-probe write carrying a fresh "no" replaces the image verdict
	// only; the audio verdict survives.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "m", SupportsImages: false, ImagesProbed: true, ProbedAt: 30,
	}); err != nil {
		t.Fatalf("image re-probe write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "m")
	if got.ImagesProbed && got.SupportsImages {
		t.Errorf("image verdict = %+v, want replaced with the fresh no", got)
	}
	if !got.SupportsAudio || got.AudioProbedAt != 20 {
		t.Errorf("after image re-probe = %+v, want the audio verdict intact", got)
	}

	// Provider-scoped reads: the row probed on p does not answer for q.
	if _, ok, _ := GetModelCapabilityOn(database, "m", "q"); ok {
		t.Error("GetModelCapabilityOn(q) matched a row probed on p")
	}
	if _, ok, _ := GetModelCapabilityOn(database, "m", "p"); !ok {
		t.Error("GetModelCapabilityOn(p) missed its own row")
	}
}

// TestSetModelCapability_AudioProbeMethod pins migration 096's method
// column: a canary verdict stamps its method and reads verified; an
// image-modality write (no audio fields) preserves both the verdict and
// the method; a legacy acceptance-only row (method "" — the old sine
// probe) reads UNverified so catalogue/listing outrank it and the sweep
// re-probes it; a refusal "no" reads verified (refusals were reliable
// under either probe, and 096 backfills them to method=refusal).
func TestSetModelCapability_AudioProbeMethod(t *testing.T) {
	database := newCapabilityDB(t)

	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "heard", SupportsAudio: true, AudioProbedAt: 20, AudioProbeMethod: AudioProbeMethodCanary,
	}); err != nil {
		t.Fatalf("canary write: %v", err)
	}
	got, ok, _ := GetModelCapability(database, "heard")
	if !ok || !got.SupportsAudio || !got.AudioVerdictVerified() || got.AudioProbeMethod != AudioProbeMethodCanary {
		t.Errorf("canary row = %+v ok=%v, want verified canary yes", got, ok)
	}

	// An image-only write must not disturb the audio verdict or its method.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "heard", SupportsImages: true, ImagesProbed: true, ProbedAt: 30,
	}); err != nil {
		t.Fatalf("image write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "heard")
	if !got.SupportsAudio || got.AudioProbeMethod != AudioProbeMethodCanary || !got.AudioVerdictVerified() {
		t.Errorf("after image write = %+v, want canary audio verdict intact", got)
	}

	// Legacy acceptance-only "yes": probed, but unverified.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "legacy", SupportsAudio: true, AudioProbedAt: 20,
	}); err != nil {
		t.Fatalf("legacy write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "legacy")
	if got.AudioVerdictVerified() {
		t.Errorf("legacy row = %+v, want unverified (acceptance-only)", got)
	}
	if !got.SupportsAudio || got.AudioProbedAt != 20 {
		t.Errorf("legacy row = %+v, want its (advisory) verdict preserved for the sweep to re-probe", got)
	}

	// A refusal "no" is verified.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "refused", SupportsAudio: false, AudioProbedAt: 20, AudioProbeMethod: AudioProbeMethodRefusal,
	}); err != nil {
		t.Fatalf("refusal write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "refused")
	if got.SupportsAudio || !got.AudioVerdictVerified() {
		t.Errorf("refusal row = %+v, want verified no", got)
	}

	// A method without a verdict timestamp is not a verdict.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "half", SupportsAudio: true, AudioProbeMethod: AudioProbeMethodCanary,
	}); err != nil {
		t.Fatalf("half write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "half")
	if got.AudioVerdictVerified() {
		t.Errorf("method-only row = %+v, want unverified (no AudioProbedAt)", got)
	}
}

// TestSetModelCapability_AttemptStamps pins migration 097's one-time
// semantics at the store layer: an inconclusive attempt (stamp only, no
// verdict) persists, settles its modality against re-probing, and merges
// per modality exactly like a verdict does; a definitive verdict stamps
// its own attempt when the caller did not; a legacy acceptance-only row
// stays unsettled for audio until its canary attempt stamps it.
func TestSetModelCapability_AttemptStamps(t *testing.T) {
	database := newCapabilityDB(t)

	// Inconclusive image attempt: stamp only. Settled for probing, no verdict.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "flaky", ProviderID: "p", ImagesAttemptedAt: 10,
	}); err != nil {
		t.Fatalf("attempt write: %v", err)
	}
	got, ok, _ := GetModelCapability(database, "flaky")
	if !ok || got.ImagesAttemptedAt != 10 || got.ImagesProbed || got.ImagesSettled() != true {
		t.Errorf("attempt row = %+v ok=%v, want stamp 10, no verdict, settled", got, ok)
	}
	if got.AudioSettled() {
		t.Errorf("image attempt settled audio too: %+v; modalities settle independently", got)
	}

	// An audio attempt merges without touching the image stamp.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "flaky", AudioAttemptedAt: 20,
	}); err != nil {
		t.Fatalf("audio attempt write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "flaky")
	if got.ImagesAttemptedAt != 10 || got.AudioAttemptedAt != 20 || !got.AudioSettled() {
		t.Errorf("after audio attempt = %+v, want stamps 10/20, audio settled", got)
	}

	// A definitive verdict with no explicit stamp stamps its own attempt.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "heard", SupportsImages: true, ImagesProbed: true, ProbedAt: 30,
		SupportsAudio: true, AudioProbedAt: 40, AudioProbeMethod: AudioProbeMethodCanary,
	}); err != nil {
		t.Fatalf("verdict write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "heard")
	if got.ImagesAttemptedAt != 30 || got.AudioAttemptedAt != 40 {
		t.Errorf("verdict row stamps = %d/%d, want 30/40 (verdict implies attempt)", got.ImagesAttemptedAt, got.AudioAttemptedAt)
	}

	// A legacy acceptance-only audio row is NOT settled by its stamp-less
	// verdict (migration 096 semantics preserved) — but the canary re-probe's
	// inconclusive attempt settles it without inventing a verdict.
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "legacy", SupportsAudio: true, AudioProbedAt: 20,
	}); err != nil {
		t.Fatalf("legacy write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "legacy")
	if got.AudioSettled() {
		t.Errorf("legacy acceptance row settled: %+v; it still owes its canary attempt", got)
	}
	if err := SetModelCapability(database, &ModelCapability{
		ModelID: "legacy", AudioAttemptedAt: 50,
	}); err != nil {
		t.Fatalf("legacy attempt write: %v", err)
	}
	got, _, _ = GetModelCapability(database, "legacy")
	if !got.AudioSettled() || !got.SupportsAudio || got.AudioProbedAt != 20 {
		t.Errorf("after canary attempt = %+v, want settled with the advisory verdict intact", got)
	}
}

// TestDeleteModelCapabilityForProvider pins the disconnect clear: only the
// rows probed on the departing provider go.
func TestDeleteModelCapabilityForProvider(t *testing.T) {
	database := newCapabilityDB(t)
	for _, c := range []*ModelCapability{
		{ModelID: "a", ProviderID: "gone", SupportsAudio: true, AudioProbedAt: 5},
		{ModelID: "b", ProviderID: "kept", SupportsAudio: true, AudioProbedAt: 5},
	} {
		if err := SetModelCapability(database, c); err != nil {
			t.Fatalf("seed %s: %v", c.ModelID, err)
		}
	}
	if err := DeleteModelCapabilityForProvider(database, "gone"); err != nil {
		t.Fatalf("delete for provider: %v", err)
	}
	if _, ok, _ := GetModelCapability(database, "a"); ok {
		t.Error("row probed on the departed provider survived")
	}
	if _, ok, _ := GetModelCapability(database, "b"); !ok {
		t.Error("row probed on a kept provider was deleted")
	}
	// AllModelCapabilities (the boot seed) sees the survivor.
	rows, err := AllModelCapabilities(database)
	if err != nil || len(rows) != 1 || rows[0].ModelID != "b" {
		t.Errorf("AllModelCapabilities = %+v err=%v, want just b", rows, err)
	}
}

// TestSessionProviderRoundTrips pins the session `provider` column: it must
// survive a write and a read, so a model id served by more than one provider can
// be resolved to the one the user actually chose rather than whichever the
// registry happens to walk first.
func TestSessionProviderRoundTrips(t *testing.T) {
	database := newCapabilityDB(t)
	store := NewStore(database)

	sess := &Session{
		ID: NewSessionID(), Directory: "d", Title: "t",
		Model: "glm-5.3-flash", Provider: "ogx",
		SessionType: "build", CreatedAt: Now(), UpdatedAt: Now(),
	}
	if err := store.Create(sess); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := store.Get(sess.ID)
	if err != nil || got == nil {
		t.Fatalf("get: err=%v sess=%v", err, got)
	}
	if got.Model != "glm-5.3-flash" || got.Provider != "ogx" {
		t.Fatalf("round trip = model %q provider %q, want glm-5.3-flash/ogx", got.Model, got.Provider)
	}

	// Update must carry the provider too — the session's own PATCH path uses it.
	got.Provider = "openai"
	if err := store.Update(got); err != nil {
		t.Fatalf("update: %v", err)
	}
	again, err := store.Get(sess.ID)
	if err != nil || again == nil {
		t.Fatalf("re-get: err=%v sess=%v", err, again)
	}
	if again.Provider != "openai" {
		t.Fatalf("after update provider = %q, want openai", again.Provider)
	}
}

// TestSetModelPreference_RoundTripsCustomModelMetadata pins the five columns a
// user fills in for a model no catalogue knows — window, output ceiling, per-1M
// prices and image support. They must survive the write, read back on the same
// (id, providerId) row, and be cleared by a write that leaves them empty, since
// 0/false means "not configured" and falls back to catalogue/provider facts.
func TestSetModelPreference_RoundTripsCustomModelMetadata(t *testing.T) {
	database := newCapabilityDB(t)

	want := &ModelPreference{
		ID: "my-custom-model", ProviderID: "openai", DisplayName: "My Model",
		Enabled: true, IsCustom: true, Collection: "Mine",
		ContextWindow: 200000, MaxOutputTokens: 32000,
		InputPricePerM: 3.5, OutputPricePerM: 14,
		SupportsImages: true, CreatedAt: 1, UpdatedAt: 1,
	}
	if err := SetModelPreference(database, want); err != nil {
		t.Fatalf("set: %v", err)
	}
	prefs, err := GetModelPreferences(database)
	if err != nil || len(prefs) != 1 {
		t.Fatalf("get: err=%v n=%d", err, len(prefs))
	}
	got := prefs[0]
	if got.ContextWindow != 200000 || got.MaxOutputTokens != 32000 ||
		got.InputPricePerM != 3.5 || got.OutputPricePerM != 14 || !got.SupportsImages {
		t.Errorf("round trip = %+v, want 200000/32000/3.5/14/images", got)
	}

	// An upsert that leaves the metadata empty clears it.
	if err := SetModelPreference(database, &ModelPreference{
		ID: want.ID, ProviderID: want.ProviderID, Enabled: false, IsCustom: true,
		CreatedAt: 2, UpdatedAt: 2,
	}); err != nil {
		t.Fatalf("second set: %v", err)
	}
	prefs, err = GetModelPreferences(database)
	if err != nil || len(prefs) != 1 {
		t.Fatalf("second get: err=%v n=%d", err, len(prefs))
	}
	if got := prefs[0]; got.ContextWindow != 0 || got.MaxOutputTokens != 0 ||
		got.InputPricePerM != 0 || got.OutputPricePerM != 0 || got.SupportsImages || got.Enabled {
		t.Errorf("after clearing write = %+v, want every metadata field zero and disabled", got)
	}
}
