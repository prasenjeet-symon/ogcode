package consul_agent

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"Timestamp":"2021-12-11 10:35:30 +0000 UTC","Gauges":[{"Name":"consul.runtime.alloc_bytes","Value":1,"Labels":{}}],"Points":[],"Counters":[],"Samples":[]}`))
	}))
	defer ts.Close()

	plugin := &ConsulAgent{URL: ts.URL}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	require.Error(t, plugin.Gather(&acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
