package sqlserver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenSQLServerDefaultServerWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["sqlserver"]
	require.True(t, found)
	plugin, ok := creator().(*SQLServer)
	require.True(t, ok)
	require.Empty(t, plugin.Servers)
	require.NoError(t, plugin.Init())

	require.Len(t, plugin.Servers, 1)
	secret, err := plugin.Servers[0].Get()
	require.NoError(t, err)
	defer secret.Destroy()
	require.Equal(t, "Server=.;app name=telegraf;log=1;", secret.String())
}
