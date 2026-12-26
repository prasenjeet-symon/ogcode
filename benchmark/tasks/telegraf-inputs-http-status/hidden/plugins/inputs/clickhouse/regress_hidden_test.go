package clickhouse

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"data": []}`))
	}))
	defer ts.Close()

	ch := &ClickHouse{Servers: []string{ts.URL}}
	acc := &testutil.Accumulator{}
	err := ch.Gather(acc)
	require.True(t, err != nil || acc.FirstError() != nil, "expected an error")
}
