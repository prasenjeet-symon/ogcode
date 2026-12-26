package powerdns

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenPowerdnsDefaultSocketWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["powerdns"]
	require.True(t, found)
	plugin, ok := creator().(*Powerdns)
	require.True(t, ok)
	require.Empty(t, plugin.UnixSockets)

	var acc testutil.Accumulator
	err := plugin.Gather(&acc)
	// Without a configured socket the default control socket is queried,
	// which does not exist here and must therefore be reported.
	require.Error(t, err)
	require.Contains(t, err.Error(), "pdns.controlsocket")
}
