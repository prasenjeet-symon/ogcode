package logstash

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"host":"h","version":"6.0.0","id":"abc","name":"n","jvm":{"threads":{"count":1,"peak_count":2}},"process":{"open_file_descriptors":1,"max_file_descriptors":10}}`))
	}))
	defer ts.Close()

	plugin := &Logstash{URL: ts.URL, Log: testutil.Logger{}}
	client, err := plugin.createHTTPClient()
	require.NoError(t, err)
	plugin.client = client

	var acc testutil.Accumulator
	require.Error(t, plugin.gatherProcessStats(ts.URL+processStatsNode, &acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
