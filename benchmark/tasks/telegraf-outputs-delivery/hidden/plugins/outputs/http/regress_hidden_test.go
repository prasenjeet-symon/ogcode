package http

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/plugins/serializers/influx"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRejectedWriteIsReported(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			defer ts.Close()

			serializer := &influx.Serializer{}
			require.NoError(t, serializer.Init())
			plugin := &HTTP{URL: ts.URL, Method: http.MethodPost, Log: testutil.Logger{}}
			plugin.SetSerializer(serializer)
			require.NoError(t, plugin.Connect())

			m := metric.New("cpu", map[string]string{}, map[string]interface{}{"value": 42.0}, time.Unix(0, 0))
			require.Error(t, plugin.Write([]telegraf.Metric{m}))
		})
	}
}
