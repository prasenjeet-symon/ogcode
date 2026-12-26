package azure_monitor

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/go-autorest/autorest"
	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/internal"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

// A rejected request that may succeed later must neither be reported as
// accepted nor as permanently rejected, so that the metrics are retried.
func TestHiddenTransientRejectionKeepsMetrics(t *testing.T) {
	tref := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	t.Setenv("AZURE_CLIENT_ID", "fake")
	t.Setenv("AZURE_USERNAME", "fake")
	t.Setenv("AZURE_PASSWORD", "fake")

	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			defer ts.Close()

			plugin := AzureMonitor{
				EndpointURL:          "http://" + ts.Listener.Addr().String(),
				Region:               "test",
				ResourceID:           "/test",
				TimestampLimitPast:   config.Duration(20 * time.Minute),
				TimestampLimitFuture: config.Duration(4 * time.Minute),
				Log:                  testutil.Logger{},
				timeFunc:             func() time.Time { return tref },
			}
			require.NoError(t, plugin.Init())
			plugin.preparer = autorest.CreatePreparer(autorest.NullAuthorizer{}.WithAuthorization())
			require.NoError(t, plugin.Connect())
			defer plugin.Close()

			input := []telegraf.Metric{
				metric.New(
					"cpu-value",
					map[string]string{"host": "a"},
					map[string]interface{}{"min": float64(42), "max": float64(42), "sum": float64(42), "count": int64(1)},
					tref,
				),
			}
			err := plugin.Write(input)
			require.Error(t, err)

			var pwe *internal.PartialWriteError
			require.ErrorAs(t, err, &pwe)
			require.Empty(t, pwe.MetricsAccept)
			require.Empty(t, pwe.MetricsReject)
		})
	}
}
