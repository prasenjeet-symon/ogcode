package powerdns_recursor

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenPowerdnsRecursorDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["powerdns_recursor"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*PowerdnsRecursor)
	require.True(t, ok)

	require.NoError(t, plugin.Init())
	require.Equal(t, []string{"/var/run/pdns_recursor.controlsocket"}, plugin.UnixSockets)
}
