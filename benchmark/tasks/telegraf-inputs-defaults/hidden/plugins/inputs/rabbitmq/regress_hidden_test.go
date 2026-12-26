package rabbitmq

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRabbitMQDefaultURLWhenUnset(t *testing.T) {
	creator, found := inputs.Inputs["rabbitmq"]
	require.True(t, found)
	plugin, ok := creator().(*RabbitMQ)
	require.True(t, ok)
	plugin.Log = testutil.Logger{}
	require.NoError(t, plugin.Init())
	require.Empty(t, plugin.URL)

	_, _ = plugin.requestEndpoint("/api/overview")
	require.Equal(t, "http://localhost:15672", plugin.URL)
}
