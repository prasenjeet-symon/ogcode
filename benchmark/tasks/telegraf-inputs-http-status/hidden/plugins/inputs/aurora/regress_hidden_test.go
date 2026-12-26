package aurora

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func hiddenGather(t *testing.T, leaderhealth, varsjson int) *testutil.Accumulator {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/leaderhealth":
			w.WriteHeader(leaderhealth)
		case "/vars.json":
			w.WriteHeader(varsjson)
			_, _ = w.Write([]byte(`{"variable_scrape_events": 2958, "variable_scrape_events_per_sec": 1.0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(ts.Close)

	u, err := url.Parse(ts.URL)
	require.NoError(t, err)

	var acc testutil.Accumulator
	plugin := &Aurora{Schedulers: []string{u.String()}}
	require.NoError(t, plugin.Gather(&acc))
	return &acc
}

func TestHiddenVarsErrorStatusIsFailure(t *testing.T) {
	acc := hiddenGather(t, http.StatusOK, http.StatusNotFound)
	require.Error(t, acc.FirstError())
	require.Empty(t, acc.GetTelegrafMetrics())
}
