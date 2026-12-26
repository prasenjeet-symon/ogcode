package tacacs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenTacacsDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["tacacs"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*Tacacs)
	require.True(t, ok)
	plugin.Log = testutil.Logger{}
	plugin.Username = config.NewSecret([]byte("user"))
	plugin.Password = config.NewSecret([]byte("pass"))
	plugin.Secret = config.NewSecret([]byte("secret"))
	require.NoError(t, plugin.Init())
	require.Equal(t, []string{"127.0.0.1:49"}, plugin.Servers)
}
