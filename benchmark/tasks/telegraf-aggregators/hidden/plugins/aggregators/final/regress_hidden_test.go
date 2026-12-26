package final

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFinalEmitsSeriesOnce(t *testing.T) {
	agg := newFinal()
	agg.OutputStrategy = "periodic"
	require.NoError(t, agg.Init())

	agg.Add(metric.New("m", map[string]string{"host": "a"}, map[string]interface{}{"v": int64(1)}, time.Unix(1530939936, 0)))
	acc := testutil.Accumulator{}
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, int64(1), acc.Metrics[0].Fields["v_final"])

	agg.Reset()
	acc.ClearMetrics()
	agg.Push(&acc)
	require.Empty(t, acc.Metrics)

	agg.Add(metric.New("m", map[string]string{"host": "b"}, map[string]interface{}{"v": int64(2)}, time.Unix(1530939937, 0)))
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, "b", acc.Metrics[0].Tags["host"])
}

func TestHiddenFinalTimedOutSeriesEmittedOnce(t *testing.T) {
	agg := newFinal()
	require.NoError(t, agg.Init())

	agg.Add(metric.New("m", map[string]string{"host": "a"}, map[string]interface{}{"v": int64(1)}, time.Unix(1530939936, 0)))
	acc := testutil.Accumulator{}
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)

	acc.ClearMetrics()
	agg.Push(&acc)
	require.Empty(t, acc.Metrics)
}
