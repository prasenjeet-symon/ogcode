package dropwizard

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenDropwizardParsedTagBeatsDefault(t *testing.T) {
	const input = `{
	"tags": {"tag1": "green"},
	"metrics": {
		"counters": {"measurement": {"count": 1}},
		"meters": {}, "gauges": {}, "histograms": {}, "timers": {}
	}
}`
	p := &Parser{MetricRegistryPath: "metrics", TagsPath: "tags"}
	p.SetDefaultTags(map[string]string{"tag1": "default", "dc": "east"})
	require.NoError(t, p.Init())

	metrics, err := p.Parse([]byte(input))
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	require.Equal(t, map[string]string{"metric_type": "counter", "tag1": "green", "dc": "east"}, metrics[0].Tags())
}
