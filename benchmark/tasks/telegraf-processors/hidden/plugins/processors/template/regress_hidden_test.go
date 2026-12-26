package template

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenTemplateFailingTemplateUnchanged(t *testing.T) {
	for _, plugin := range []*Template{
		{Tag: "out", Template: `{{ index .Tags 5 }}`},
		{Tag: `{{ index .Tags 5 }}`, Template: `{{ .Name }}`},
	} {
		plugin.Log = testutil.Logger{}
		require.NoError(t, plugin.Init())

		input := metric.New("m", map[string]string{"a": "b"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
		expected := input.Copy()

		actual := plugin.Apply(input)
		testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
	}
}
