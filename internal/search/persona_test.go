package search

import "testing"

func TestPersonasForOSFiltersByFamily(t *testing.T) {
	for _, p := range personasForOS("darwin") {
		if p.os != "macos" {
			t.Errorf("darwin pool contains %q (os %q); want macos only", p.name, p.os)
		}
	}
	for _, p := range personasForOS("windows") {
		if p.os != "windows" {
			t.Errorf("windows pool contains %q (os %q); want windows only", p.name, p.os)
		}
	}
	if len(personasForOS("darwin")) == 0 || len(personasForOS("windows")) == 0 {
		t.Error("darwin/windows pools must be non-empty")
	}
}

func TestPersonasForOSUnknownReturnsAll(t *testing.T) {
	if got := personasForOS("linux"); len(got) != len(personas) {
		t.Errorf("linux pool = %d; want full pool %d", len(got), len(personas))
	}
}

func TestEveryPersonaHasOS(t *testing.T) {
	for _, p := range personas {
		if p.os != "macos" && p.os != "windows" {
			t.Errorf("persona %q has os %q; want macos or windows", p.name, p.os)
		}
	}
}

func TestPersonaByNameStillPins(t *testing.T) {
	if p, ok := personaByName("chrome-133-windows"); !ok || p.os != "windows" {
		t.Errorf("personaByName windows pin = %+v, %v", p, ok)
	}
}
