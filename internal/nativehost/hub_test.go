package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/hub"
	"github.com/prasenjeet-symon/ogcode/internal/version"
)

// setEnsureHub injects the hub seam for one test: the native host must never
// spawn a real hub from a test binary.
func setEnsureHub(t *testing.T, fn func(context.Context) (hub.Info, error)) {
	t.Helper()
	original := ensureHubFor
	ensureHubFor = fn
	t.Cleanup(func() { ensureHubFor = original })
}

// A hub request answers the one endpoint the extension dials for every
// project: the hub's port and its permanent key.
func TestHubRequestReturnsTheHubEndpointAndKey(t *testing.T) {
	setEnsureHub(t, func(context.Context) (hub.Info, error) {
		return hub.Info{Port: 7800, Key: "0123456789abcdef"}, nil
	})

	raw, err := json.Marshal(dispatch([]byte(`{"type":"hub"}`), nil))
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	var reply hubReplyBody
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("reply is not a hub reply: %v", err)
	}
	if !reply.OK || reply.Port != 7800 || reply.Key != "0123456789abcdef" {
		t.Fatalf("hub reply = %+v, want ok port 7800 and the key", reply)
	}
	if reply.Version != version.Version {
		t.Fatalf("hub reply version = %q, want %q", reply.Version, version.Version)
	}
}

// A hub that cannot be started is a clean ok:false with the reason, so the
// side panel can say why instead of hanging on a missing reply.
func TestHubRequestReportsAnUnavailableHub(t *testing.T) {
	setEnsureHub(t, func(context.Context) (hub.Info, error) {
		return hub.Info{}, errors.New("hub did not start")
	})

	raw, err := json.Marshal(dispatch([]byte(`{"type":"hub"}`), nil))
	if err != nil {
		t.Fatalf("marshal reply: %v", err)
	}
	var reply hubReplyBody
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatalf("reply is not a hub reply: %v", err)
	}
	if reply.OK {
		t.Fatalf("hub reply = %+v, want ok:false", reply)
	}
	if reply.Error == "" {
		t.Fatal("an unavailable hub must name the reason")
	}
}
