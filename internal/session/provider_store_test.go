package session

import (
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// TestDeleteProviderConfig pins the removal half of the provider_config CRUD:
// a delete drops exactly the row it names, leaves the others untouched, and a
// delete of an id with no row is a no-op (the caller-facing DELETE route is
// idempotent on top of this).
func TestDeleteProviderConfig(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	for _, id := range []string{"vendor-a", "vendor-b"} {
		if err := SetProviderConfig(database, &ProviderConfig{
			ProviderID: id,
			APIKey:     "sk-" + id,
			BaseURL:    "https://" + id + ".example/v1",
		}); err != nil {
			t.Fatalf("set %s: %v", id, err)
		}
	}

	if err := DeleteProviderConfig(database, "vendor-a"); err != nil {
		t.Fatalf("delete vendor-a: %v", err)
	}
	rows, err := GetAllProviderConfigs(database)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].ProviderID != "vendor-b" {
		t.Fatalf("expected only vendor-b to remain, got %d rows", len(rows))
	}

	// Deleting an id with no row is a no-op, not an error.
	if err := DeleteProviderConfig(database, "vendor-a"); err != nil {
		t.Fatalf("delete missing row: %v", err)
	}
}

// TestProviderConfigMaxConcurrentRoundTrips pins the per-provider in-flight
// ceiling: it is stored beside the credentials, read back by both getters, and
// zero means "unset" rather than a stored limit.
func TestProviderConfigMaxConcurrentRoundTrips(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	if err := SetProviderConfig(database, &ProviderConfig{
		ProviderID:    "openai",
		APIKey:        "sk-openai",
		BaseURL:       "https://api.example/v1",
		MaxConcurrent: 6,
	}); err != nil {
		t.Fatalf("set: %v", err)
	}

	got, err := GetProviderConfig(database, "openai")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.MaxConcurrent != 6 {
		t.Fatalf("max concurrent = %d, want 6", got.MaxConcurrent)
	}

	rows, err := GetAllProviderConfigs(database)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 || rows[0].MaxConcurrent != 6 {
		t.Fatalf("list max concurrent = %+v, want one row with 6", rows)
	}

	// Rotating a key keeps the ceiling; clearing it stores zero again.
	if err := SetProviderConfig(database, &ProviderConfig{
		ProviderID:    "openai",
		APIKey:        "sk-rotated",
		BaseURL:       "https://api.example/v1",
		MaxConcurrent: 6,
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err = GetProviderConfig(database, "openai")
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if got.APIKey != "sk-rotated" || got.MaxConcurrent != 6 {
		t.Fatalf("after update key=%q max=%d, want sk-rotated/6", got.APIKey, got.MaxConcurrent)
	}

	if err := SetProviderConfig(database, &ProviderConfig{ProviderID: "openai", MaxConcurrent: 0}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	got, err = GetProviderConfig(database, "openai")
	if err != nil {
		t.Fatalf("get after clear: %v", err)
	}
	if got.MaxConcurrent != 0 {
		t.Fatalf("max concurrent after clear = %d, want 0", got.MaxConcurrent)
	}
}
