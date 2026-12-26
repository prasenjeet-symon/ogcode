package cloudevents

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenBatchEventsSkipUnencodable(t *testing.T) {
	s := &Serializer{BatchFormat: "events", Log: &testutil.Logger{}}
	require.NoError(t, s.Init())
	metrics := []telegraf.Metric{
		metric.New("cpu", map[string]string{}, map[string]interface{}{"v": 1.0}, time.Unix(1, 0)),
		metric.New("cpu", map[string]string{}, map[string]interface{}{"v": math.NaN()}, time.Unix(2, 0)),
		metric.New("cpu", map[string]string{}, map[string]interface{}{"v": 3.0}, time.Unix(3, 0)),
	}
	buf, err := s.SerializeBatch(metrics)
	require.NoError(t, err)
	var events []map[string]interface{}
	require.NoError(t, json.Unmarshal(buf, &events))
	require.Len(t, events, 2)
}
