package nsq

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingEndpointDoesNotStopOthers(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, responseV1)
	}))
	defer good.Close()

	n := newNSQ()
	n.Endpoints = []string{bad.URL, good.URL}

	var acc testutil.Accumulator
	_ = n.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("nsq_server"))
}
