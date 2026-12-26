package derivative

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenDerivativeSecondPeriodStartsAtLastEvent(t *testing.T) {
	d := newDerivative()
	d.Log = testutil.Logger{}
	require.NoError(t, d.Init())

	tags := map[string]string{"host": "a"}
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	d.Add(metric.New("m", tags, map[string]interface{}{"value": int64(0)}, t0))
	d.Add(metric.New("m", tags, map[string]interface{}{"value": int64(10)}, t0.Add(10*time.Second)))
	acc := testutil.Accumulator{}
	d.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.InDelta(t, 1.0, acc.Metrics[0].Fields["value_rate"], 1e-9)

	d.Reset()
	acc.ClearMetrics()
	d.Add(metric.New("m", tags, map[string]interface{}{"value": int64(30)}, t0.Add(20*time.Second)))
	d.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	// (30-10)/10s: the rate continues from the last event of the previous period.
	require.InDelta(t, 2.0, acc.Metrics[0].Fields["value_rate"], 1e-9)
}
