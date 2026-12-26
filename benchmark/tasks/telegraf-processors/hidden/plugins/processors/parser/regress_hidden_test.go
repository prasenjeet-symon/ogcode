package parser

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/plugins/parsers/value"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenParserMissingTagIsSilentlySkipped(t *testing.T) {
	logger := &testutil.CaptureLogger{Name: "processors.parser"}
	plugin := &Parser{
		ParseTags: []string{"payload"},
		Log:       logger,
	}
	vp := &value.Parser{MetricName: "m", DataType: "string", FieldName: "parsed"}
	require.NoError(t, vp.Init())
	plugin.SetParser(vp)
	require.NoError(t, plugin.Init())

	input := metric.New("m", map[string]string{"other": "x"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
	require.Empty(t, logger.Messages())
}
