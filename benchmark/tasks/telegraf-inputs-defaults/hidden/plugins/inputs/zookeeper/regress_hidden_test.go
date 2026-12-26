package zookeeper

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenZookeeperDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["zookeeper"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*Zookeeper)
	require.True(t, ok)

	require.NoError(t, plugin.Init())
	require.Equal(t, []string{":2181"}, plugin.Servers)
}
