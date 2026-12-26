package valuecounter

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenValueCounterResetStartsNewPeriod(t *testing.T) {
	vc := newValueCounter().(*ValueCounter)
	vc.Fields = []string{"status"}

	tags := map[string]string{"host": "a"}
	vc.Add(metric.New("m", tags, map[string]interface{}{"status": int64(200)}, time.Now()))
	vc.Add(metric.New("m", tags, map[string]interface{}{"status": int64(200)}, time.Now()))
	acc := testutil.Accumulator{}
	vc.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, map[string]interface{}{"status_200": 2}, acc.Metrics[0].Fields)

	vc.Reset()
	acc.ClearMetrics()
	vc.Add(metric.New("m", tags, map[string]interface{}{"status": int64(404)}, time.Now()))
	vc.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, map[string]interface{}{"status_404": 1}, acc.Metrics[0].Fields)
}
