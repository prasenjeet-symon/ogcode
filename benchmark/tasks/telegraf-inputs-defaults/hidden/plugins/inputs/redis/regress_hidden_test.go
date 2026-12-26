package redis

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRedisDefaultServerWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["redis"]
	require.True(t, found)
	plugin, ok := creator().(*Redis)
	require.True(t, ok)
	plugin.Log = testutil.Logger{}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	_ = plugin.Gather(&acc)
	require.Equal(t, []string{"tcp://localhost:6379"}, plugin.Servers)
	require.Len(t, plugin.clients, 1)
}
