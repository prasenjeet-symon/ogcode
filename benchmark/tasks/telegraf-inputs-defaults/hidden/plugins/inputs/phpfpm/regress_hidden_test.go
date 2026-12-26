package phpfpm

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
)

func TestHiddenPhpfpmDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["phpfpm"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*Phpfpm)
	require.True(t, ok)

	require.NoError(t, plugin.Init())
	require.Equal(t, []string{"http://127.0.0.1/status"}, plugin.Urls)
}
