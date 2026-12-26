package raindrops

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
		_, _ = w.Write([]byte(`calling: 100
writing: 200
0.0.0.0:8080 active: 1
0.0.0.0:8080 queued: 2`))
	}))
	defer ts.Close()

	plugin := &Raindrops{Urls: []string{ts.URL + "/_raindrops"}, httpClient: &http.Client{}}

	var acc testutil.Accumulator
	require.Error(t, acc.GatherError(plugin.Gather))
	require.Empty(t, acc.GetTelegrafMetrics())
}
