package port_name

import (
	"strings"
	"testing"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenPortNameMissingProtocolUsesDefault(t *testing.T) {
	services = readServices(strings.NewReader("http 80/tcp www\ntftp 69/udp\n"))

	tests := []struct {
		name   string
		plugin PortName
	}{
		{"protocol tag", PortName{SourceTag: "port", Dest: "service", DefaultProtocol: "tcp", ProtocolTag: "proto"}},
		{"protocol field", PortName{SourceTag: "port", Dest: "service", DefaultProtocol: "tcp", ProtocolField: "proto"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plugin := tt.plugin
			plugin.Log = testutil.Logger{}

			input := metric.New("meas", map[string]string{"port": "80"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))
			expected := metric.New("meas", map[string]string{"port": "80", "service": "http"}, map[string]interface{}{"v": int64(1)}, time.Unix(0, 0))

			actual := plugin.Apply(input)
			testutil.RequireMetricsEqual(t, []telegraf.Metric{expected}, actual)
		})
	}
}
