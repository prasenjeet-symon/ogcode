package redis_sentinel

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenRedisSentinelDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["redis_sentinel"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*RedisSentinel)
	require.True(t, ok)
	require.NoError(t, plugin.Init())
	require.Equal(t, []string{"tcp://localhost:26379"}, plugin.Servers)
}
