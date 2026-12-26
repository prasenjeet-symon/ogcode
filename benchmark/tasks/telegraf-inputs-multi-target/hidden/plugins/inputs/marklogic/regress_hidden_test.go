package marklogic

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingHostDoesNotStopOthers(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "broken") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, response)
	}))
	defer ts.Close()

	ml := &Marklogic{
		Hosts: []string{"broken", "example1"},
		URL:   ts.URL,
	}
	require.NoError(t, ml.Init())

	var acc testutil.Accumulator
	_ = ml.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("marklogic"))
}
