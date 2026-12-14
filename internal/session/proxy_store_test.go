package session

import (
	"path/filepath"
	"testing"

	"github.com/prasenjeet-symon/ogcode/internal/db"
	"github.com/prasenjeet-symon/ogcode/internal/proxy"
)

func TestProxyConfigStore(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	// Nothing stored yet: the empty Config, so the environment alone
	// decides — the pre-feature behaviour.
	if got, err := GetProxyConfig(database); err != nil || !got.Empty() {
		t.Fatalf("initial GetProxyConfig = %+v, %v; want empty, nil", got, err)
	}

	want := proxy.Config{
		HTTP:    "http://127.0.0.1:8118",
		All:     "socks5://127.0.0.1:1089",
		NoProxy: "localhost, internal.local",
	}
	if err := SetProxyConfig(database, want); err != nil {
		t.Fatalf("SetProxyConfig: %v", err)
	}
	if got, err := GetProxyConfig(database); err != nil || got != want {
		t.Fatalf("GetProxyConfig after set = %+v, %v; want %+v, nil", got, err, want)
	}

	// A second set updates the singleton row rather than failing.
	want.All = ""
	if err := SetProxyConfig(database, want); err != nil {
		t.Fatalf("SetProxyConfig update: %v", err)
	}
	if got, err := GetProxyConfig(database); err != nil || got != want {
		t.Fatalf("GetProxyConfig after update = %+v, %v; want %+v, nil", got, err, want)
	}

	// Clearing stores empties — back to env-only.
	if err := SetProxyConfig(database, proxy.Config{}); err != nil {
		t.Fatalf("SetProxyConfig clear: %v", err)
	}
	if got, err := GetProxyConfig(database); err != nil || !got.Empty() {
		t.Fatalf("GetProxyConfig after clear = %+v, %v; want empty, nil", got, err)
	}

	// A nil database is the no-database case of the CLI paths.
	if got, err := GetProxyConfig(nil); err != nil || !got.Empty() {
		t.Fatalf("nil GetProxyConfig = %+v, %v; want empty, nil", got, err)
	}
	if err := SetProxyConfig(nil, want); err != nil {
		t.Fatalf("nil SetProxyConfig: %v", err)
	}
}

func TestApplyProxyConfigLoadsStoredSetting(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	defer proxy.Set(proxy.Config{})

	stored := proxy.Config{All: "socks5://127.0.0.1:1089"}
	if err := SetProxyConfig(database, stored); err != nil {
		t.Fatalf("SetProxyConfig: %v", err)
	}
	got, err := ApplyProxyConfig(database)
	if err != nil {
		t.Fatalf("ApplyProxyConfig: %v", err)
	}
	if got != stored {
		t.Fatalf("applied = %+v, want %+v", got, stored)
	}
	if cur := proxy.Current(); cur != stored {
		t.Fatalf("resolver current = %+v, want %+v (boot must load the stored setting)", cur, stored)
	}
}
