package mailchimp

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenErrorStatusIsFailure(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"id":"42694e9e57","campaign_title":"Jokes","emails_sent":200}`))
	}))
	defer ts.Close()

	u, err := url.ParseRequestURI(ts.URL)
	require.NoError(t, err)

	plugin := MailChimp{
		api:        &chimpAPI{url: u, log: testutil.Logger{}},
		CampaignID: "test",
	}

	var acc testutil.Accumulator
	require.Error(t, plugin.Gather(&acc))
	require.Empty(t, acc.GetTelegrafMetrics())
}
