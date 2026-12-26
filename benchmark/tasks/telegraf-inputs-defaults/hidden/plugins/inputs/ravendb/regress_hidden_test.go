package ravendb

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRavenDBDefaultWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["ravendb"]
	require.True(t, found)
	var in telegraf.Input = creator()
	plugin, ok := in.(*RavenDB)
	require.True(t, ok)
	plugin.Log = testutil.Logger{}
	require.NoError(t, plugin.Init())
	require.Equal(t, "http://localhost:8080", plugin.URL)
}
