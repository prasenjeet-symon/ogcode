package splunkmetric

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
)

func TestHiddenStringFieldsSkipped(t *testing.T) {
	m := metric.New(
		"cpu",
		map[string]string{"cpu": "cpu0"},
		map[string]interface{}{"usage_idle": 5.0, "model": "ARMv7 Processor"},
		time.Unix(0, 0),
	)
	for _, multi := range []bool{false, true} {
		s := &Serializer{MultiMetric: multi}
		buf, err := s.Serialize(m)
		require.NoError(t, err)
		out := string(buf)
		require.Contains(t, out, "usage_idle")
		require.NotContains(t, out, "ARMv7", out)
		require.NotContains(t, out, "model", out)
	}
}
