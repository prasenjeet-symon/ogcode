package openmetrics

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenOpenMetricsParsedLabelBeatsDefault(t *testing.T) {
	for _, version := range []int{1, 2} {
		p := &Parser{MetricVersion: version}
		p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
		require.NoError(t, p.Init())

		metrics, err := p.Parse([]byte("# TYPE foo gauge\nfoo{host=\"web1\"} 1\n# EOF\n"))
		require.NoError(t, err)
		require.Len(t, metrics, 1)
		require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, metrics[0].Tags(), "version %d", version)
	}
}
