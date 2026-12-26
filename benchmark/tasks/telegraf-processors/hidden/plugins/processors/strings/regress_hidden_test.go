package strings

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenStringsMissingTagUnchanged(t *testing.T) {
	plugin := &Strings{
		Lowercase: []converter{{Tag: "host"}},
		Replace:   []converter{{Tag: "host", Dest: "host_clean", Old: "a", New: "b"}},
	}
	input := metric.New("cpu", map[string]string{"dc": "A"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
