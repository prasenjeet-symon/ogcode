package jenkins

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenSourceTagIPv6Literal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/json" {
			//nolint:errcheck // test handler
			w.Write([]byte(`{"jobs":[]}`))
			return
		}
		if r.URL.EscapedPath() == "/computer/api/json" {
			//nolint:errcheck // test handler
			w.Write([]byte(`{"busyExecutors":1,"totalExecutors":2,"computer":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	_, port, err := net.SplitHostPort(ts.Listener.Addr().String())
	require.NoError(t, err)

	plugin := &Jenkins{
		Log:             testutil.Logger{},
		URL:             "http://[::ffff:127.0.0.1]:" + port,
		ResponseTimeout: config.Duration(2 * time.Second),
	}
	var acc testutil.Accumulator
	require.NoError(t, acc.GatherError(plugin.Gather))

	require.True(t, acc.HasMeasurement("jenkins"))
	require.Equal(t, "::ffff:127.0.0.1", acc.TagValue("jenkins", "source"))
	require.Equal(t, port, acc.TagValue("jenkins", "port"))
}
