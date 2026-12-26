package carbon2

import (
	"strings"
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
	for _, format := range []string{"field_separate", "metric_includes_field"} {
		s := &Serializer{Format: format}
		require.NoError(t, s.Init())
		buf, err := s.Serialize(m)
		require.NoError(t, err)
		out := string(buf)
		require.Equal(t, 1, strings.Count(out, "\n"), out)
		require.Contains(t, out, "usage_idle")
		require.NotContains(t, out, "ARMv7")
		require.NotContains(t, out, "model")
	}
}
