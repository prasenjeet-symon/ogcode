package grok

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenGrokParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{
		Measurement: "m",
		Patterns:    []string{"%{WORD:host:tag} %{NUMBER:value:float}"},
		Log:         testutil.Logger{},
	}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	m, err := p.ParseLine("web1 3.5")
	require.NoError(t, err)
	require.NotNil(t, m)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, m.Tags())
}
