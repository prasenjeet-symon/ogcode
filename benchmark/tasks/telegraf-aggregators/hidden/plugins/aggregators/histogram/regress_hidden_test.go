package histogram

import (
	"testing"
	"time"

	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenHistogramResetClearsCounts(t *testing.T) {
	cfg := []bucketConfig{{
		Metric:  "hidden_metric",
		Fields:  []string{"a"},
		Buckets: []float64{0.0, 10.0, 20.0},
	}}
	for _, cumulative := range []bool{true} {
		h := newTestHistogram(cfg, true, cumulative, false)

		h.Add(metric.New("hidden_metric", map[string]string{}, map[string]interface{}{"a": 15.0}, time.Now()))
		h.Add(metric.New("hidden_metric", map[string]string{}, map[string]interface{}{"a": 16.0}, time.Now()))
		acc := &testutil.Accumulator{}
		h.Push(acc)
		assertContainsTaggedField(t, acc, "hidden_metric", fields{"a_bucket": int64(2)}, tags{bucketRightTag: bucketPosInf})

		h.Reset()
		h.Add(metric.New("hidden_metric", map[string]string{}, map[string]interface{}{"a": 5.0}, time.Now()))
		acc = &testutil.Accumulator{}
		h.Push(acc)
		assertContainsTaggedField(t, acc, "hidden_metric", fields{"a_bucket": int64(1)}, tags{bucketRightTag: bucketPosInf})
	}
}
