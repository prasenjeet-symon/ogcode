package json

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenJSONParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{
		MetricName:  "m",
		TagKeys:     []string{"host"},
		DefaultTags: map[string]string{"host": "default", "dc": "east"},
	}
	require.NoError(t, p.Init())

	metrics, err := p.Parse([]byte(`{"a": 5, "host": "web1"}`))
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, metrics[0].Tags())
}
