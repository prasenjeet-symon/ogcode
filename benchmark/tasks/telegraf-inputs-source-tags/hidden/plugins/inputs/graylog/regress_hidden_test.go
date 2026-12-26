package graylog

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenServerTagIPv6Literal(t *testing.T) {
	plugin := genMockGrayLog(validJSON, 200)[0]
	plugin.Servers = []string{"http://[::ffff:127.0.0.1]:12900/system/metrics/multiple"}

	var acc testutil.Accumulator
	require.NoError(t, acc.GatherError(plugin.Gather))

	acc.AssertContainsTaggedFields(t, "jvm.cl.loaded",
		map[string]interface{}{"value": float64(18910)},
		map[string]string{
			"name":   "loaded",
			"type":   "gauge",
			"port":   "12900",
			"server": "::ffff:127.0.0.1",
		},
	)
}
