package minmax

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenMinMaxResetStartsNewPeriod(t *testing.T) {
	agg := newMinMax()
	tags := map[string]string{"host": "a"}
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(1)}, time.Now()))
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(100)}, time.Now()))
	acc := testutil.Accumulator{}
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, float64(1), acc.Metrics[0].Fields["a_min"])
	require.Equal(t, float64(100), acc.Metrics[0].Fields["a_max"])

	agg.Reset()
	acc.ClearMetrics()
	agg.Add(metric.New("m", tags, map[string]interface{}{"a": int64(50)}, time.Now()))
	agg.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, float64(50), acc.Metrics[0].Fields["a_min"])
	require.Equal(t, float64(50), acc.Metrics[0].Fields["a_max"])
}
