package tomcat

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`<status><jvm><memory free='1' total='2' max='3'/></jvm></status>`))
	}))
	defer ts.Close()

	plugin := Tomcat{URL: ts.URL, Username: "tomcat", Password: "s3cret"}

	var acc testutil.Accumulator
	require.Error(t, plugin.Gather(&acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
