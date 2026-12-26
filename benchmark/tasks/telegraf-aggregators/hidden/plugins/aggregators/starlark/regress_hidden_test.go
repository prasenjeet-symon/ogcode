package starlark

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenStarlarkResetRunsScript(t *testing.T) {
	plugin, err := newMinMax()
	require.NoError(t, err)

	tags := map[string]string{"host": "a"}
	plugin.Add(metric.New("m", tags, map[string]interface{}{"a": int64(1)}, time.Now()))
	plugin.Add(metric.New("m", tags, map[string]interface{}{"a": int64(100)}, time.Now()))
	acc := testutil.Accumulator{}
	plugin.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, int64(1), acc.Metrics[0].Fields["a_min"])
	require.Equal(t, int64(100), acc.Metrics[0].Fields["a_max"])

	plugin.Reset()
	acc.ClearMetrics()
	plugin.Add(metric.New("m", tags, map[string]interface{}{"a": int64(50)}, time.Now()))
	plugin.Push(&acc)
	require.Len(t, acc.Metrics, 1)
	require.Equal(t, int64(50), acc.Metrics[0].Fields["a_min"])
	require.Equal(t, int64(50), acc.Metrics[0].Fields["a_max"])
}
