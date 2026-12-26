package rethinkdb

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRethinkDBDefaultServerWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["rethinkdb"]
	require.True(t, found)
	plugin, ok := creator().(*RethinkDB)
	require.True(t, ok)
	require.Empty(t, plugin.Servers)

	var acc testutil.Accumulator
	err := plugin.Gather(&acc)
	// The local default server is queried; nothing listens there, so the
	// failure has to be surfaced.
	require.True(t, err != nil || len(acc.Errors) > 0)
}
