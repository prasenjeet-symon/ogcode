package prometheusremotewrite

import (
	"testing"
	"time"

	"github.com/golang/snappy"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenEmptyTagsOmitted(t *testing.T) {
	m := metric.New(
		"prometheus",
		map[string]string{"host": "h1", "cpu": ""},
		map[string]interface{}{"time_idle": 42.0},
		time.Unix(0, 0),
	)
	s := &Serializer{Log: &testutil.CaptureLogger{}}
	data, err := s.SerializeBatch([]telegraf.Metric{m})
	require.NoError(t, err)
	raw, err := snappy.Decode(nil, data)
	require.NoError(t, err)
	var req prompb.WriteRequest
	require.NoError(t, req.Unmarshal(raw))
	require.Len(t, req.Timeseries, 1)
	names := make(map[string]string)
	for _, l := range req.Timeseries[0].Labels {
		names[l.Name] = l.Value
	}
	require.Equal(t, "h1", names["host"])
	require.NotContains(t, names, "cpu")
}
