package burrow

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.ReplaceAll(strings.TrimLeft(r.RequestURI, "/"), "/", "_")
		body, err := os.ReadFile("./testdata/" + name + ".json")
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	plugin := &Burrow{Servers: []string{ts.URL}}
	acc := &testutil.Accumulator{}
	err := plugin.Gather(acc)
	require.True(t, err != nil || acc.FirstError() != nil, "expected an error")
	require.Empty(t, acc.GetTelegrafMetrics())
}
