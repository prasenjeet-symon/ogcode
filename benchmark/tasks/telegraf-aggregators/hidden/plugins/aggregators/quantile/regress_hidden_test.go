package quantile

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenQuantileResetStartsNewPeriod(t *testing.T) {
	q := &Quantile{Compression: 100, AlgorithmType: "exact R7", Quantiles: []float64{0.5}, Log: testutil.Logger{}}
	require.NoError(t, q.Init())

	tags := map[string]string{"host": "a"}
	for _, v := range []float64{1, 2, 3} {
		q.Add(metric.New("m", tags, map[string]interface{}{"a": v}, time.Now()))
	}
	acc := testutil.Accumulator{}
	q.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.InDelta(t, 2.0, acc.Metrics[0].Fields["a_050"], 1e-9)

	q.Reset()
	acc.ClearMetrics()
	for _, v := range []float64{100, 200, 300} {
		q.Add(metric.New("m", tags, map[string]interface{}{"a": v}, time.Now()))
	}
	q.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.InDelta(t, 200.0, acc.Metrics[0].Fields["a_050"], 1e-9)
}
