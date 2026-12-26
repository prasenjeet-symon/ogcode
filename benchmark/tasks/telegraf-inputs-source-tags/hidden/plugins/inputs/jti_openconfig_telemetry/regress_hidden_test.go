package jti_openconfig_telemetry

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenDeviceTagIPv6Literal(t *testing.T) {
	_, port, err := net.SplitHostPort(cfg.Servers[0])
	require.NoError(t, err)

	plugin := &OpenConfigTelemetry{
		Log:             testutil.Logger{},
		Servers:         []string{"[::ffff:127.0.0.1]:" + port},
		Sensors:         []string{"/sensor"},
		SampleFrequency: config.Duration(10 * time.Millisecond),
	}
	var acc testutil.Accumulator
	require.NoError(t, plugin.Start(&acc))
	defer plugin.Stop()

	require.Eventually(t, func() bool { return acc.HasMeasurement("/sensor") }, 5*time.Second, 10*time.Millisecond)
	acc.AssertContainsTaggedFields(t, "/sensor",
		map[string]interface{}{
			"/sensor/intKey":   int64(10),
			"_sequence":        uint64(0),
			"_timestamp":       uint64(0),
			"_component_id":    uint32(0),
			"_subcomponent_id": uint32(0),
		},
		map[string]string{
			"device":       "::ffff:127.0.0.1",
			"/sensor/@tag": "tagValue",
			"system_id":    "",
			"path":         "/sensor",
		},
	)
}
