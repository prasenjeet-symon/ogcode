package filepath

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFilepathMissingTagUnchanged(t *testing.T) {
	plugin := &Filepath{
		BaseName: []baseOpts{{Tag: "path"}},
		DirName:  []baseOpts{{Tag: "path", Dest: "dir"}},
		Clean:    []baseOpts{{Tag: "path", Dest: "clean"}},
	}
	input := metric.New("files", map[string]string{"other": "x"}, map[string]interface{}{"n": int64(1)}, time.Unix(0, 0))
	expected := input.Copy()

	actual := plugin.Apply(input)
	testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
}
