package pivot

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenPivotMissingTagKeepsValueField(t *testing.T) {
	plugin := &Pivot{TagKey: "name", ValueKey: "value"}
	input := metric.New("cpu", map[string]string{"foo": "idle"}, map[string]interface{}{"value": int64(42)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
