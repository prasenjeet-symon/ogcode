package collectd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCollectdParsedTagBeatsDefault(t *testing.T) {
	buf, err := writeValueList(t.Context(), singleMetric.vl)
	require.NoError(t, err)
	data, err := buf.Bytes()
	require.NoError(t, err)

	p := &Parser{}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	metrics, err := p.Parse(data)
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	tags := metrics[0].Tags()
	require.Equal(t, "xyzzy", tags["host"])
	require.Equal(t, "east", tags["dc"])
}
