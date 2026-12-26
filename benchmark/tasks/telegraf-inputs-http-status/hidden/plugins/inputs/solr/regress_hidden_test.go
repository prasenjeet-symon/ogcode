package solr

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
		_, _ = w.Write([]byte(`{"lucene":{"solr-spec-version":"7.0.0"}}`))
	}))
	defer ts.Close()

	plugin := &Solr{Servers: []string{ts.URL}, Log: &testutil.Logger{}}
	require.NoError(t, plugin.Init())

	var info map[string]interface{}
	require.Error(t, plugin.query(ts.URL+"/solr/admin/info/system?wt=json", &info))
}
