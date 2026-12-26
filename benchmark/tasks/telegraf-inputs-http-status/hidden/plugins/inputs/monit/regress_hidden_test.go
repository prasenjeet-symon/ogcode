package monit

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`<monit><server><version>5.2</version><localhostname>h</localhostname></server></monit>`))
	}))
	defer ts.Close()

	plugin := &Monit{Address: ts.URL}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	require.Error(t, plugin.Gather(&acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
