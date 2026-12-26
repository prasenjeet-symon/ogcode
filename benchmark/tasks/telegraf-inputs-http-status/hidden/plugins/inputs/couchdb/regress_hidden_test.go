package couchdb_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/plugins/inputs/couchdb"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"couchdb": {"request_time": {"current": 18.0, "sum": 18.0, "mean": 18.0, "min": 1.0, "max": 20.0}}}`))
	}))
	defer ts.Close()

	plugin := &couchdb.CouchDB{Hosts: []string{ts.URL + "/_stats"}}

	var acc testutil.Accumulator
	require.Error(t, acc.GatherError(plugin.Gather))
	require.Empty(t, acc.GetTelegrafMetrics())
}
