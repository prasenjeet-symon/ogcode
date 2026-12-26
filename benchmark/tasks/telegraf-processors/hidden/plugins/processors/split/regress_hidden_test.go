package split

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenSplitNoMatchingFieldsEmitsNothingExtra(t *testing.T) {
	plugin := &Split{
		Templates: []template{
			{Name: "sensor1", Fields: []string{"sensor1_*"}},
			{Name: "sensor2", Fields: []string{"sensor2_*"}},
		},
	}
	require.NoError(t, plugin.Init())

	input := metric.New("metric", map[string]string{"tag": "fake"}, map[string]interface{}{"value": float64(42)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
