package opentsdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenOpenTSDBParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})

	m, err := p.ParseLine("put sys.cpu.user 1356998400 42.5 host=web1")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, m.Tags())
}
