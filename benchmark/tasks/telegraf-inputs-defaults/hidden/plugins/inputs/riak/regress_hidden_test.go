package riak

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRiakDefaultServerWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["riak"]
	require.True(t, found)
	plugin, ok := creator().(*Riak)
	require.True(t, ok)
	require.Empty(t, plugin.Servers)

	var acc testutil.Accumulator
	_ = plugin.Gather(&acc)
	require.Equal(t, []string{"http://127.0.0.1:8098"}, plugin.Servers)
}
