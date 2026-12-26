package amon

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRejectedWriteIsReported(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			defer ts.Close()

			plugin := &Amon{ServerKey: "key", AmonInstance: ts.URL, Log: testutil.Logger{}}
			require.NoError(t, plugin.Connect())
			require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1.0, "cpu")}))
		})
	}
}

func TestHiddenAcceptedWriteSucceeds(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	plugin := &Amon{ServerKey: "key", AmonInstance: ts.URL, Log: testutil.Logger{}}
	require.NoError(t, plugin.Connect())
	require.NoError(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1.0, "cpu")}))
}
