package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/metric"
	"github.com/influxdata/telegraf/selfstat"
)

func hiddenGaugeMetrics(n int) []telegraf.Metric {
	metrics := make([]telegraf.Metric, 0, n)
	for i := 0; i < n; i++ {
		metrics = append(metrics, metric.New(
			"cpu",
			map[string]string{"host": "localhost"},
			map[string]interface{}{"value": float64(i)},
			time.Unix(int64(i), 0),
		))
	}
	return metrics
}

func hiddenGaugeBuffer(t *testing.T, id, strategy string, capacity int) Buffer {
	t.Helper()
	path := ""
	if strategy == "disk_write_through" {
		path = t.TempDir()
	}
	buf, err := NewBuffer("hidden_gauge", id, "", capacity, strategy, path, false)
	require.NoError(t, err)
	t.Cleanup(func() {
		buf.Close()
		selfstat.Unregister("write", "buffer_size", map[string]string{"_id": id, "output": "hidden_gauge"})
	})
	return buf
}

func TestHiddenMemoryBufferSizeGaugeAfterSuccessfulWrite(t *testing.T) {
	buf := hiddenGaugeBuffer(t, "hidden-mem-full", "memory", 10)
	buf.Add(hiddenGaugeMetrics(5)...)
	require.Equal(t, int64(5), buf.Stats().BufferSize.Get())

	tx := buf.BeginTransaction(5)
	require.Len(t, tx.Batch, 5)
	tx.AcceptAll()
	buf.EndTransaction(tx)

	require.Equal(t, 0, buf.Len())
	require.Equal(t, int64(0), buf.Stats().BufferSize.Get(), "buffer_size gauge after the write")
}

func TestHiddenMemoryBufferSizeGaugeAfterPartialWrite(t *testing.T) {
	buf := hiddenGaugeBuffer(t, "hidden-mem-partial", "memory", 10)
	buf.Add(hiddenGaugeMetrics(6)...)

	tx := buf.BeginTransaction(4)
	require.Len(t, tx.Batch, 4)
	tx.Accept = []int{0, 1}
	tx.Reject = []int{2}
	buf.EndTransaction(tx)

	require.Equal(t, 3, buf.Len())
	require.Equal(t, int64(3), buf.Stats().BufferSize.Get(), "buffer_size gauge after the write")
}

func TestHiddenDiskBufferSizeGaugeAfterSuccessfulWrite(t *testing.T) {
	buf := hiddenGaugeBuffer(t, "hidden-disk-full", "disk_write_through", 10)
	buf.Add(hiddenGaugeMetrics(5)...)
	require.Equal(t, int64(5), buf.Stats().BufferSize.Get())

	tx := buf.BeginTransaction(5)
	require.Len(t, tx.Batch, 5)
	tx.AcceptAll()
	buf.EndTransaction(tx)

	require.Equal(t, 0, buf.Len())
	require.Equal(t, int64(0), buf.Stats().BufferSize.Get(), "buffer_size gauge after the write")
}

func TestHiddenDiskBufferSizeGaugeAfterPartialWrite(t *testing.T) {
	buf := hiddenGaugeBuffer(t, "hidden-disk-partial", "disk_write_through", 10)
	buf.Add(hiddenGaugeMetrics(6)...)

	tx := buf.BeginTransaction(4)
	require.Len(t, tx.Batch, 4)
	tx.Accept = []int{0, 1}
	tx.Reject = []int{2}
	buf.EndTransaction(tx)

	require.Equal(t, 3, buf.Len())
	require.Equal(t, int64(3), buf.Stats().BufferSize.Get(), "buffer_size gauge after the write")
}

type hiddenGaugeOutput struct{}

func (*hiddenGaugeOutput) SampleConfig() string            { return "" }
func (*hiddenGaugeOutput) Connect() error                  { return nil }
func (*hiddenGaugeOutput) Close() error                    { return nil }
func (*hiddenGaugeOutput) Write(_ []telegraf.Metric) error { return nil }

func TestHiddenRunningOutputBufferSizeGaugeAfterFlush(t *testing.T) {
	for _, strategy := range []string{"memory", "disk_write_through"} {
		t.Run(strategy, func(t *testing.T) {
			id := "hidden-ro-" + strategy
			cfg := &OutputConfig{
				Name:            "hidden_gauge",
				ID:              id,
				BufferStrategy:  strategy,
				BufferDirectory: t.TempDir(),
			}
			ro, err := NewRunningOutput(&hiddenGaugeOutput{}, cfg, 100, 100)
			require.NoError(t, err)
			t.Cleanup(func() {
				ro.Close()
				selfstat.Unregister("write", "buffer_size", map[string]string{"_id": id, "output": "hidden_gauge"})
			})

			for _, m := range hiddenGaugeMetrics(7) {
				ro.AddMetric(m)
			}
			require.Equal(t, int64(7), ro.buffer.Stats().BufferSize.Get())

			require.NoError(t, ro.Write())
			require.Equal(t, 0, ro.BufferLength())
			require.Equal(t, int64(0), ro.buffer.Stats().BufferSize.Get(), "buffer_size gauge after the flush")
		})
	}
}
