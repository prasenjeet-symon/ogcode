package fritzbox

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tdrn-org/go-tr064/mock"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenSourceTagIPv6Literal(t *testing.T) {
	mockDir := filepath.Join("testdata", "testcases", "device", "mock")
	services, err := os.ReadDir(mockDir)
	require.NoError(t, err)
	serviceMocks := make([]*mock.ServiceMock, 0, len(services))
	for _, service := range services {
		serviceMocks = append(serviceMocks, mock.ServiceMockFromFile("/"+service.Name(), filepath.Join(mockDir, service.Name(), "response.xml")))
	}
	tr064Server := mock.Start(mockDir, serviceMocks...)
	defer tr064Server.Stop(t.Context())

	// Address the loopback mock server through an IPv6 literal
	serverURL, err := url.Parse(tr064Server.Server().String())
	require.NoError(t, err)
	serverURL.Host = net.JoinHostPort("::ffff:"+serverURL.Hostname(), serverURL.Port())

	plugin := &Fritzbox{
		URLs:    []string{serverURL.String()},
		Collect: []string{"device"},
		Timeout: config.Duration(10 * time.Second),
		Log:     &testutil.Logger{Name: "fritzbox"},
	}
	require.NoError(t, plugin.Init())

	var acc testutil.Accumulator
	require.NoError(t, acc.GatherError(plugin.Gather))

	metrics := acc.GetTelegrafMetrics()
	require.NotEmpty(t, metrics)
	for _, m := range metrics {
		source, found := m.GetTag("source")
		require.True(t, found)
		require.Equal(t, "::ffff:127.0.0.1", source)
	}
}
