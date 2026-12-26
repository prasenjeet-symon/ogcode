package icinga2

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenServerTagIPv6Literal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/objects/services" {
			//nolint:errcheck // test handler
			w.Write([]byte(icinga2ServiceResponse))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	_, port, err := net.SplitHostPort(ts.Listener.Addr().String())
	require.NoError(t, err)

	plugin := &Icinga2{
		Server:  "http://[::ffff:127.0.0.1]:" + port,
		Objects: []string{"services"},
	}
	require.NoError(t, plugin.Init())
	var acc testutil.Accumulator
	require.NoError(t, plugin.Gather(&acc))

	acc.AssertContainsTaggedFields(t, "icinga2_services",
		map[string]interface{}{
			"name":       "ef017af8-c684-4f3f-bb20-0dfe9fcd3dbe",
			"state_code": int64(0),
		},
		map[string]string{
			"display_name":  "eq-par.dc2.fr",
			"check_command": "check-bgp-juniper-netconf",
			"state":         "ok",
			"source":        "someserverfqdn.net",
			"server":        "::ffff:127.0.0.1",
			"port":          port,
			"scheme":        "http",
		},
	)
}
