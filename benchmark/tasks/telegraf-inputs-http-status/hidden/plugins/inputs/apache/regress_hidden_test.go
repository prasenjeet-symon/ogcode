package apache

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintln(w, "ServerVersion: Apache/2.4.7 (Ubuntu)\nBusyWorkers: 3\nIdleWorkers: 7\nTotal Accesses: 100")
	}))
	defer ts.Close()

	a := Apache{Urls: []string{ts.URL}}

	var acc testutil.Accumulator
	require.Error(t, acc.GatherError(a.Gather))
	require.Empty(t, acc.GetTelegrafMetrics())
}
