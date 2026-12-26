package json

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/metric"
)

func TestHiddenNegativeInfSkipped(t *testing.T) {
	m := metric.New(
		"cpu",
		map[string]string{},
		map[string]interface{}{"a": math.Inf(-1), "b": 1.0},
		time.Unix(0, 0),
	)
	s := Serializer{}
	require.NoError(t, s.Init())
	buf, err := s.Serialize(m)
	require.NoError(t, err)
	require.JSONEq(t, `{"fields":{"b":1},"name":"cpu","tags":{},"timestamp":0}`, string(buf))
}
