package timestamp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenTimestampUnparsableValueUnchanged(t *testing.T) {
	for _, dest := range []string{"unix", "2006-01-02"} {
		plugin := &Timestamp{
			Field:             "timestamp",
			SourceFormat:      "2006-01-02T15:04:05Z",
			DestinationFormat: dest,
		}
		require.NoError(t, plugin.Init())

		input := metric.New("m", map[string]string{}, map[string]interface{}{"timestamp": "not a time"}, time.Unix(0, 0))
		expected := input.Copy()

		actual := plugin.Apply(input)
		testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
	}
}
