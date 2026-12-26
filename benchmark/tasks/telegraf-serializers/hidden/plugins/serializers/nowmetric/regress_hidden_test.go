package nowmetric

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
)

func TestHiddenStringFieldsSkipped(t *testing.T) {
	m := metric.New(
		"cpu",
		map[string]string{"host": "h1"},
		map[string]interface{}{"usage_idle": 5.0, "model": "ARMv7 Processor"},
		time.Unix(0, 0),
	)
	for _, batch := range []bool{false, true} {
		s := &Serializer{}
		var buf []byte
		var err error
		if batch {
			buf, err = s.SerializeBatch([]telegraf.Metric{m})
		} else {
			buf, err = s.Serialize(m)
		}
		require.NoError(t, err)
		var records []map[string]interface{}
		require.NoError(t, json.Unmarshal(buf, &records))
		require.Len(t, records, 1, string(buf))
		require.Equal(t, "usage_idle", records[0]["metric_type"])
	}
}
