package dcos

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
				fmt.Fprintln(w, `{"cluster": "a", "slaves": [{"id": "a"}]}`)
			}))
			defer ts.Close()

			u, err := url.Parse(ts.URL)
			require.NoError(t, err)

			client := newClusterClient(u, defaultResponseTimeout, 1, nil)
			summary, err := client.getSummary(t.Context())
			require.Error(t, err)
			require.Nil(t, summary)
		})
	}
}
