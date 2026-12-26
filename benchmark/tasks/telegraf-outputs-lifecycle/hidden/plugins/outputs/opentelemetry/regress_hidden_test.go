package opentelemetry

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenCloseAfterFailedConnect(t *testing.T) {
	o := &OpenTelemetry{
		ServiceAddress: "127.0.0.1:1",
		Log:            testutil.Logger{},
	}
	o.ClientConfig.TLSCA = "/nonexistent/ca.pem"
	require.Error(t, o.Connect())
	require.NotPanics(t, func() { require.NoError(t, o.Close()) })
}
