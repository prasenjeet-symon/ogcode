package redfish

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	plugin := &Redfish{
		Address:          ts.URL,
		Username:         config.NewSecret([]byte("test")),
		Password:         config.NewSecret([]byte("test")),
		ComputerSystemID: "System.Embedded.1",
		IncludeMetrics:   []string{"thermal", "power"},
	}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	require.Error(t, plugin.Gather(&acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
