package scale

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenScaleNonNumericFieldUnchanged(t *testing.T) {
	factor, offset := 2.0, 10.0
	plugin := &Scale{
		Scalings: []scaling{{Fields: []string{"*"}, Factor: &factor, Offset: &offset}},
		Log:      testutil.Logger{},
	}
	require.NoError(t, plugin.Init())

	input := metric.New("m", map[string]string{}, map[string]interface{}{"state": "ok", "level": float64(5)}, time.Unix(0, 0))
	expected := metric.New("m", map[string]string{}, map[string]interface{}{"state": "ok", "level": float64(20)}, time.Unix(0, 0))

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
