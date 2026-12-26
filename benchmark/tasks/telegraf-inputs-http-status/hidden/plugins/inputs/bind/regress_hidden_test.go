package bind

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

// serveWithStatus serves the files below testdata, but always with the given status.
func hiddenServer(status int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(r.URL.Path)))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
}

func hiddenCheck(t *testing.T, path string) {
	t.Helper()
	ts := hiddenServer(http.StatusNotFound)
	defer ts.Close()

	b := Bind{
		Urls:                 []string{ts.URL + path},
		GatherMemoryContexts: true,
		GatherViews:          true,
		client:               http.Client{Timeout: 4 * time.Second},
	}

	var acc testutil.Accumulator
	require.Error(t, acc.GatherError(b.Gather))
	require.Empty(t, acc.GetTelegrafMetrics())
}

func TestHiddenJSONErrorStatusIsFailure(t *testing.T) {
	hiddenCheck(t, "/json/v1")
}

func TestHiddenXMLv2ErrorStatusIsFailure(t *testing.T) {
	hiddenCheck(t, "/xml/v2")
}

func TestHiddenXMLv3ErrorStatusIsFailure(t *testing.T) {
	hiddenCheck(t, "/xml/v3")
}
