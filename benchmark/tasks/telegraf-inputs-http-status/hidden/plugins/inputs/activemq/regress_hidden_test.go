package activemq

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		switch r.URL.Path {
		case "/admin/xml/queues.jsp":
			_, _ = w.Write([]byte(`<queues><queue name="q1"><stats size="1" consumerCount="1" enqueueCount="1" dequeueCount="1"/></queue></queues>`))
		case "/admin/xml/topics.jsp":
			_, _ = w.Write([]byte(`<topics><topic name="t1"><stats size="1" consumerCount="1" enqueueCount="1" dequeueCount="1"/></topic></topics>`))
		default:
			_, _ = w.Write([]byte(`<subscribers></subscribers>`))
		}
	}))
	defer ts.Close()

	plugin := ActiveMQ{
		URL:      ts.URL,
		Webadmin: "admin",
	}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	err := plugin.Gather(&acc)
	require.Error(t, err)
	require.Empty(t, acc.GetTelegrafMetrics())
}
