package prometheusremotewrite

import (
	"testing"

	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
)

func hiddenWriteRequest(t *testing.T) []byte {
	t.Helper()
	req := prompb.WriteRequest{
		Timeseries: []prompb.TimeSeries{{
			Labels: []prompb.Label{
				{Name: "__name__", Value: "foo"},
				{Name: "host", Value: "web1"},
			},
			Samples: []prompb.Sample{{Value: 1, Timestamp: 1000}},
		}},
	}
	data, err := req.Marshal()
	require.NoError(t, err)
	return data
}

func hiddenCheckVersion(t *testing.T, version int) {
	t.Helper()
	p := &Parser{MetricVersion: version}
	p.SetDefaultTags(map[string]string{"host": "default", "dc": "east"})
	require.NoError(t, p.Init())

	metrics, err := p.Parse(hiddenWriteRequest(t))
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, metrics[0].Tags())
}

func TestHiddenPromRemoteWriteV1ParsedLabelBeatsDefault(t *testing.T) {
	hiddenCheckVersion(t, 1)
}

func TestHiddenPromRemoteWriteV2ParsedLabelBeatsDefault(t *testing.T) {
	hiddenCheckVersion(t, 2)
}
