package s2geo

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenS2GeoIncompleteCoordinates(t *testing.T) {
	plugin := &S2Geo{LatField: "lat", LonField: "lon", TagKey: "s2_cell_id", CellLevel: 9}

	for _, fields := range []map[string]interface{}{
		{"lat": 48.8566},
		{"lon": 2.3522},
	} {
		input := metric.New("pos", map[string]string{}, fields, time.Unix(0, 0))
		expected := input.Copy()

		actual := plugin.Apply(input)
		testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
	}
}
