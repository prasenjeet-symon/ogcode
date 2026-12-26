package hddtemp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenSourceTagIPv6Literal(t *testing.T) {
	plugin := &HDDTemp{
		fetcher: newMockFetcher(),
		Address: "[::ffff:127.0.0.1]:7634",
		Devices: []string{"*"},
	}

	var acc testutil.Accumulator
	require.NoError(t, plugin.Gather(&acc))

	acc.AssertContainsTaggedFields(t, "hddtemp",
		map[string]interface{}{"temperature": int32(13)},
		map[string]string{
			"device": "Disk1",
			"model":  "Model1",
			"unit":   "C",
			"status": "",
			"source": "::ffff:127.0.0.1",
		},
	)
}
