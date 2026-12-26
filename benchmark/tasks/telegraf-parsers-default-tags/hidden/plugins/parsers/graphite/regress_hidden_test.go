package graphite

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenGraphiteParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{Templates: []string{"servers.localhost .host.measurement*"}}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	m, err := p.ParseLine("servers.localhost.cpu_load 11 1435077219")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"host": "localhost", "dc": "east"}, m.Tags())
}

func TestHiddenGraphiteApplyTemplateParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{Templates: []string{"servers.localhost .host.measurement*"}}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	_, tags, _, err := p.ApplyTemplate("servers.localhost.cpu_load 11 1435077219")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"host": "localhost", "dc": "east"}, tags)
}
