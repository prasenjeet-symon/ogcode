package nginx_plus

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingURLDoesNotStopOthers(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header()["Content-Type"] = []string{"application/json"}
		fmt.Fprint(w, sampleStatusResponse)
	}))
	defer good.Close()

	n := &NginxPlus{
		Urls: []string{bad.URL + "/status", good.URL + "/status"},
	}

	var acc testutil.Accumulator
	_ = n.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.Positive(t, acc.NMetrics())
}
