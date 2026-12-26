package tengine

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
		_, _ = w.Write([]byte(`h,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29`))
	}))
	defer ts.Close()

	plugin := &Tengine{Urls: []string{ts.URL + "/us"}}

	var acc testutil.Accumulator
	require.Error(t, acc.GatherError(plugin.Gather))
	require.Empty(t, acc.GetTelegrafMetrics())
}
