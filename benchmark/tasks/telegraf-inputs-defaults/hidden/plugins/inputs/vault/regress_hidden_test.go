package vault

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenVaultDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["vault"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*Vault)
	require.True(t, ok)
	plugin.Token = "dummy"
	require.NoError(t, plugin.Init())
	require.Equal(t, "http://127.0.0.1:8200", plugin.URL)
}
