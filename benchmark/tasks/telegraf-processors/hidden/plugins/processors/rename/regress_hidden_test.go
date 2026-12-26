package rename

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRenameMissingTagUnchanged(t *testing.T) {
	plugin := &Rename{Replaces: []replace{{Tag: "host", Dest: "hostname"}}}
	input := metric.New("cpu", map[string]string{"dc": "a"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}

func TestHiddenRenameMissingFieldUnchanged(t *testing.T) {
	plugin := &Rename{Replaces: []replace{{Field: "value", Dest: "val"}}}
	input := metric.New("cpu", map[string]string{"dc": "a"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
