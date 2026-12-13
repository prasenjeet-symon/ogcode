package agent

import (
	"context"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/provider"
)

// countingImageProvider is a provider stub that counts every stream call and
// fails the test if one happens at all: image support is resolved from the
// user's own setting, the built-in catalogue and the provider's listing —
// never by probing the model.
type countingImageProvider struct {
	t      *testing.T
	id     string
	models []provider.ModelInfo
	calls  int
}

func (m *countingImageProvider) ID() string                   { return m.id }
func (m *countingImageProvider) Models() []provider.ModelInfo { return m.models }

func (m *countingImageProvider) StreamChat(ctx context.Context, req provider.StreamRequest) (<-chan provider.StreamEvent, error) {
	m.calls++
	m.t.Errorf("StreamChat called: image support must resolve without probing")
	ch := make(chan provider.StreamEvent)
	close(ch)
	return ch, nil
}

func newImageSupportRunner(t *testing.T, p *countingImageProvider) *LoopRunner {
	t.Helper()
	reg := provider.NewRegistry()
	reg.Register(p)
	return &LoopRunner{Registry: reg}
}

func assertNoImageStreams(t *testing.T, p *countingImageProvider) {
	t.Helper()
	if p.calls != 0 {
		t.Fatalf("resolved with %d stream call(s); want 0 — capability resolution must never probe", p.calls)
	}
}

// A catalogued vision model resolves true from the built-in catalogue alone.
func TestResolveImageSupport_CataloguedVisionModelResolvesTrue(t *testing.T) {
	p := &countingImageProvider{t: t, id: "openai"}
	lr := newImageSupportRunner(t, p)

	if !lr.resolveImageSupport(context.Background(), p, "gpt-4o") {
		t.Fatal("catalogued vision model resolved false")
	}
	assertNoImageStreams(t, p)
}

// The provider's own live listing decides an uncatalogued model: a listed
// SupportsImages answers true, a listed false or unset answers false.
func TestResolveImageSupport_ListingDecides(t *testing.T) {
	p := &countingImageProvider{t: t, id: "gateway", models: []provider.ModelInfo{
		{ID: "gateway-vision", SupportsImages: true},
		{ID: "gateway-text", SupportsImages: false},
		{ID: "gateway-silent"},
	}}
	lr := newImageSupportRunner(t, p)

	if !lr.resolveImageSupport(context.Background(), p, "gateway-vision") {
		t.Fatal("listing-level SupportsImages=true model resolved false")
	}
	if lr.resolveImageSupport(context.Background(), p, "gateway-text") {
		t.Fatal("listing-level SupportsImages=false model resolved true")
	}
	if lr.resolveImageSupport(context.Background(), p, "gateway-silent") {
		t.Fatal("listing-level unset model resolved true; want false")
	}
	assertNoImageStreams(t, p)
}

// A user override wins for a model nothing else speaks for.
func TestResolveImageSupport_UserOverrideWins(t *testing.T) {
	p := &countingImageProvider{t: t, id: "openai", models: []provider.ModelInfo{{ID: "silent-model"}}}
	lr := newImageSupportRunner(t, p)

	if lr.resolveImageSupport(context.Background(), p, "silent-model") {
		t.Fatal("silent model resolved true before the user override")
	}
	lr.Registry.SetModelOverride("silent-model", provider.CustomModelInfo{ProviderID: "openai", SupportsImages: true})
	if !lr.resolveImageSupport(context.Background(), p, "silent-model") {
		t.Fatal("user override (SupportsImages=true) did not win")
	}
	assertNoImageStreams(t, p)
}

// An uncatalogued custom model with no listing evidence and no user setting
// resolves false — and still costs no stream call.
func TestResolveImageSupport_UncataloguedCustomModelResolvesFalse(t *testing.T) {
	p := &countingImageProvider{t: t, id: "openai"}
	lr := newImageSupportRunner(t, p)

	const modelID = "acme-private-7b"
	lr.Registry.RegisterCustomModel(modelID, "openai")

	if lr.resolveImageSupport(context.Background(), p, modelID) {
		t.Fatal("uncatalogued custom model with no evidence resolved true; want false")
	}
	assertNoImageStreams(t, p)
}
