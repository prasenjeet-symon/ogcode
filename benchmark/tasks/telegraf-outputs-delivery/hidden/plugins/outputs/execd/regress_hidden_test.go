package execd

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/serializers/influx"
	"github.com/influxdata/telegraf/testutil"
)

type hiddenBrokenPipe struct{}

func (hiddenBrokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
func (hiddenBrokenPipe) Close() error              { return nil }

func TestHiddenFailedPipeWriteIsReported(t *testing.T) {
	for _, batch := range []bool{false, true} {
		serializer := &influx.Serializer{}
		require.NoError(t, serializer.Init())

		plugin := &Execd{
			Command:        []string{"unused"},
			UseBatchFormat: batch,
			serializer:     serializer,
			Log:            testutil.Logger{},
		}
		require.NoError(t, plugin.Init())
		plugin.process.Stdin = hiddenBrokenPipe{}

		require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1)}), "batch=%v", batch)
	}
}
