package hub

import (
	"encoding/json"
	"testing"
)

func TestNumberValueEdges(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
		ok   bool
	}{
		{`0`, 0, true},
		{`7`, 7, true},
		{`-3`, -3, true},
		{`7.0`, 7, true}, // whole-valued float
		{`1.9`, 0, false},
		{`null`, 0, false}, // never a number: must not read as tab id 0
		{`"7"`, 0, false},
		{`true`, 0, false},
		{``, 0, false},
	}
	for _, c := range cases {
		got, ok := numberValue(json.RawMessage(c.raw))
		if ok != c.ok || got != c.want {
			t.Errorf("numberValue(%q) = %d, %v; want %d, %v", c.raw, got, ok, c.want, c.ok)
		}
	}
	// A frame field present as JSON null (the bridge sends tab:null for a
	// tab-less op) reads as absent, not as tab 0.
	f := frame{"tab": json.RawMessage(`null`)}
	if _, ok := f.number("tab"); ok {
		t.Error("frame.number on a null tab reported ok")
	}
}

func TestProtocolNumberEdges(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{`2`, 2},
		{`1.0`, 1},
		{`1.9`, 0}, // non-whole is unknown, not a truncation
		{`"2"`, 2},
		{`null`, 0},
		{``, 0},
		{`true`, 0},
	}
	for _, c := range cases {
		if got := protocolNumber(json.RawMessage(c.raw)); got != c.want {
			t.Errorf("protocolNumber(%q) = %d, want %d", c.raw, got, c.want)
		}
	}
}
