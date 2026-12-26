package merge

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenMergeResetDiscardsMergedMetrics(t *testing.T) {
	plugin := &Merge{}
	require.NoError(t, plugin.Init())

	tags := map[string]string{"host": "a"}
	now := time.Unix(1700000000, 0)
	plugin.Add(metric.New("m", tags, map[string]interface{}{"a": int64(1)}, now))
	acc := testutil.Accumulator{}
	plugin.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, map[string]interface{}{"a": int64(1)}, acc.Metrics[0].Fields)

	plugin.Reset()
	acc.ClearMetrics()
	plugin.Add(metric.New("m", tags, map[string]interface{}{"b": int64(2)}, now))
	plugin.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, map[string]interface{}{"b": int64(2)}, acc.Metrics[0].Fields)
}
