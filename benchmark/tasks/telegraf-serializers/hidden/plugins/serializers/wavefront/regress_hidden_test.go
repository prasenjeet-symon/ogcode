package wavefront

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
)

func TestHiddenEmptyTagsOmitted(t *testing.T) {
	m := metric.New(
		"cpu",
		map[string]string{"host": "h1", "dc": "east", "rack": ""},
		map[string]interface{}{"usage_idle": 5.0},
		time.Unix(10, 0),
	)
	s := &Serializer{}
	buf, err := s.Serialize(m)
	require.NoError(t, err)
	out := string(buf)
	require.Contains(t, out, `"dc"="east"`)
	require.NotContains(t, out, "rack", out)
	require.False(t, strings.Contains(out, `=""`), out)
}
