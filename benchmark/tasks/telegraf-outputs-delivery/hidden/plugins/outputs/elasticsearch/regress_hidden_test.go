package elasticsearch

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRejectedBulkItemsAreReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/_bulk" {
			//nolint:errcheck // Ignoring returned error as it is not relevant for the test
			io.Copy(io.Discard, r.Body)
			fmt.Fprint(w, `{"took":1,"errors":true,"items":[{"index":{"_index":"test","_id":"1","status":400,`+
				`"error":{"type":"mapper_parsing_exception","reason":"failed to parse","caused_by":{"type":"x","reason":"y"}}}}]}`)
			return
		}
		fmt.Fprint(w, `{"name":"node","version":{"number":"7.10.2"},"tagline":"You Know, for Search"}`)
	}))
	defer ts.Close()

	plugin := &Elasticsearch{
		URLs:      []string{ts.URL},
		IndexName: "test-index",
		Timeout:   config.Duration(5 * time.Second),
		Log:       testutil.Logger{},
	}
	require.NoError(t, plugin.Connect())
	require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1)}))
}
