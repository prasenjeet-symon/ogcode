package basicstats

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenBasicStatsResetStartsNewPeriod(t *testing.T) {
	agg := newBasicStats()
	agg.Log = testutil.Logger{}
	agg.initConfiguredStats()

	tags := map[string]string{"foo": "bar"}
	now := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(1)}, now))
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(2)}, now.Add(time.Second)))
	acc := testutil.Accumulator{}
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.InDelta(t, 2.0, acc.Metrics[0].Fields["a_count"], 1e-9)

	agg.Reset()
	acc.ClearMetrics()
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(50)}, now.Add(2*time.Second)))
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.InDelta(t, 1.0, acc.Metrics[0].Fields["a_count"], 1e-9)
	require.InDelta(t, 50.0, acc.Metrics[0].Fields["a_min"], 1e-9)
	require.InDelta(t, 50.0, acc.Metrics[0].Fields["a_max"], 1e-9)
}

func TestHiddenBasicStatsResetDropsOldSeries(t *testing.T) {
	agg := newBasicStats()
	agg.Log = testutil.Logger{}
	agg.initConfiguredStats()

	now := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	agg.Add(metric.New("m", map[string]string{"host": "a"}, map[string]interface{}{"a": int64(1)}, now))
	agg.Reset()
	agg.Add(metric.New("m", map[string]string{"host": "b"}, map[string]interface{}{"a": int64(2)}, now))
	acc := testutil.Accumulator{}
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, "b", acc.Metrics[0].Tags["host"])
}
