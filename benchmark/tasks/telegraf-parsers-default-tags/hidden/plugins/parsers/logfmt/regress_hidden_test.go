package logfmt

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenLogfmtParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{metricName: "m", TagKeys: []string{"host"}}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	metrics, err := p.Parse([]byte("host=web1 value=1"))
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, metrics[0].Tags())

	m, err := p.ParseLine("host=web2 value=2")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"host": "web2", "dc": "east"}, m.Tags())
}
