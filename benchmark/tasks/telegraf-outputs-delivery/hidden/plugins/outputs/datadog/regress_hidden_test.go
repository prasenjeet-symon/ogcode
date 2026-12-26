package datadog

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRejectedWriteIsReported(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			defer ts.Close()

			plugin := &Datadog{URL: ts.URL, Apikey: "123456", Log: testutil.Logger{}}
			require.NoError(t, plugin.Connect())
			require.Error(t, plugin.Write(testutil.MockMetrics()))
		})
	}
}
