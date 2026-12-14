// Package provider serves OpenCode's managed gateways: Go (the subscription
// lane with included usage) and Zen (the pay-as-you-go Console lane). Both
// speak the OpenAI Chat Completions API, so each is an ordinary
// *OpenAIProvider pointed at its own endpoint with the Console key the
// connect flow stored — no protocol of its own.
//
// Two things make them different from every other OpenAI-compatible endpoint:
//
//   - The gateway's /v1/models IS the catalogue. It returns exactly the
//     models the account can call — the lane's grants plus the free model
//     every signed-in account gets — so Models() has no static fallback: a
//     list that comes back empty means the gateway is serving nothing, and a
//     fallback would present models the account cannot reach.
//
//   - The token is durable and per-install, and the gateway reads the
//     prompt_cache_key field as the session identity for routing and prompt
//     caching, so every chat request carries it (see SessionHeaderCarrier).
//
//   - The gateway meters the tokens it serves at its own rates: it publishes
//     them on /v1/models (Go) and per-endpoint listings (Zen), and nothing
//     else prices Go/Zen usage — the vendor's catalogue price is a comparison
//     yardstick, never the bill (see meteredByOwnListing in pricing.go).
//
// Registration follows the stored link, not a plan: any connected link
// registers a provider (see loadProviderMap), because every one of them can
// call the free model.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// OpenCodeProviderID is the subscription lane with included usage.
const OpenCodeProviderID = "opencode-go"

// OpenCodeZenProviderID is the pay-as-you-go Console lane.
const OpenCodeZenProviderID = "opencode-zen"

// OpenCodeAppID is the first-party identity ogcode presents to the gateway
// when it asserts its requests. It matches the `app` the connect flow
// registers with.
const OpenCodeAppID = "ogcode"

// DefaultOpenCodeGoGatewayURL is the Go lane's endpoint. OPENCODE_GO_GATEWAY_URL
// overrides it — development and staging point this at a local gateway.
const DefaultOpenCodeGoGatewayURL = "https://opencode.ai/inference/go/openai/v1"

// DefaultOpenCodeZenGatewayURL is the Zen lane's endpoint.
// OPENCODE_ZEN_GATEWAY_URL overrides it.
const DefaultOpenCodeZenGatewayURL = "https://opencode.ai/inference/openai/v1"

// OpenCodeGatewayURL returns the gateway base URL for a lane, honouring the
// lane's env override.
func OpenCodeGatewayURL(providerID string) string {
	if providerID == OpenCodeZenProviderID {
		if u := strings.TrimSpace(os.Getenv("OPENCODE_ZEN_GATEWAY_URL")); u != "" {
			return u
		}
		return DefaultOpenCodeZenGatewayURL
	}
	if u := strings.TrimSpace(os.Getenv("OPENCODE_GO_GATEWAY_URL")); u != "" {
		return u
	}
	return DefaultOpenCodeGoGatewayURL
}

// NewOpenCodeProvider creates the provider for a connected OpenCode account.
// The model is left empty on purpose: unlike the other OpenAI-compatible
// providers there is no useful guess to make, because the gateway is the only
// thing that knows what the account can reach — Models() resolves a default
// from the fetched catalogue. The collection names the lane, so the UI groups
// each lane's models under its own heading instead of collapsing both lanes
// under one provider id.
func NewOpenCodeProvider(providerID, token string) (*OpenAIProvider, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("%s: empty token", providerID)
	}
	if providerID != OpenCodeProviderID && providerID != OpenCodeZenProviderID {
		return nil, fmt.Errorf("unknown OpenCode provider %q", providerID)
	}
	collection := "Go"
	if providerID == OpenCodeZenProviderID {
		collection = "Zen"
	}
	return &OpenAIProvider{
		id:         providerID,
		apiKey:     token,
		baseURL:    OpenCodeGatewayURL(providerID),
		appID:      OpenCodeAppID,
		collection: collection,
	}, nil
}

// ErrOpenCodeTokenRevoked is CheckOpenCodePlan's answer when the gateway no
// longer accepts the stored token — the link was revoked on the web side, so
// only connecting again can restore it.
var ErrOpenCodeTokenRevoked = errors.New("opencode: the gateway no longer accepts this token")

// CheckOpenCodePlan asks the gateway, now, how many models the linked account
// can reach. It keeps "the account reaches nothing" (0, nil) apart from "the
// gateway could not be asked" (an error), because the settings screen acts on
// the first and must not on the second.
func CheckOpenCodePlan(ctx context.Context, providerID, token string) (int, error) {
	p, err := NewOpenCodeProvider(providerID, token)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.baseURL, "/")+"/models", nil)
	if err != nil {
		return 0, err
	}
	p.setChatHeaders(req)
	req.Header.Set("Accept", "application/json")

	resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: proxyTransport()}).Do(req)
	if err != nil {
		return 0, fmt.Errorf("opencode: reach gateway: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		var list oaiModelsResponse
		if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
			return 0, fmt.Errorf("opencode: decode gateway models: %w", err)
		}
		return len(list.Data), nil
	case resp.StatusCode == http.StatusUnauthorized:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		if strings.Contains(strings.ToLower(string(body)), "install token") {
			return 0, ErrOpenCodeTokenRevoked
		}
		return 0, fmt.Errorf("opencode: gateway refused this client: %s", strings.TrimSpace(string(body)))
	default:
		return 0, fmt.Errorf("opencode: gateway answered %d", resp.StatusCode)
	}
}
