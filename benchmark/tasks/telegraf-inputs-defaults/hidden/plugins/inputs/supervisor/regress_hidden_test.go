package supervisor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenSupervisorDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["supervisor"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*Supervisor)
	require.True(t, ok)

	require.NoError(t, plugin.Init())
	require.Equal(t, "http://localhost:9001/RPC2", plugin.Server)
}
