package regex

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRegexUnmatchedOptionalGroupAddsNothing(t *testing.T) {
	plugin := &Regex{
		Tags: []converter{
			{Key: "code", Pattern: `^(?P<major>\d)(?P<minor>x)?$`},
		},
		Fields: []converter{
			{Key: "request", Pattern: `^/(?P<api>\w+)(?P<query>\?.*)?$`},
		},
		Log: testutil.Logger{},
	}
	require.NoError(t, plugin.Init())

	input := metric.New("m",
		map[string]string{"code": "2"},
		map[string]interface{}{"request": "/search"},
		time.Unix(0, 0))
	expected := metric.New("m",
		map[string]string{"code": "2", "major": "2"},
		map[string]interface{}{"request": "/search", "api": "search"},
		time.Unix(0, 0))

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
