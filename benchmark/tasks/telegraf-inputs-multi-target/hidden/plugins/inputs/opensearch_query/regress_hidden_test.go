package opensearch_query

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingAggregationDoesNotStopOthers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "broken") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header()["Content-Type"] = []string{"application/json"}
		fmt.Fprint(w, `{"hits":{"total":{"relation":"eq","value":7}}}`)
	}))
	defer server.Close()

	o := &OpensearchQuery{
		URLs:    []string{server.URL},
		Timeout: config.Duration(5 * time.Second),
		Log:     testutil.Logger{},
		Aggregations: []osAggregation{
			{
				Index:           "broken-index",
				MeasurementName: "broken",
				DateField:       "@timestamp",
				QueryPeriod:     config.Duration(10 * time.Minute),
			},
			{
				Index:           "healthy-index",
				MeasurementName: "healthy",
				DateField:       "@timestamp",
				QueryPeriod:     config.Duration(10 * time.Minute),
			},
		},
	}
	require.NoError(t, o.Init())

	var acc testutil.Accumulator
	_ = o.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("healthy"))
}
