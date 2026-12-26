package exec

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/serializers/influx"
	"github.com/influxdata/telegraf/testutil"
)

type hiddenFailingRunner struct{}

func (hiddenFailingRunner) Run(time.Duration, []string, []string, io.Reader) error {
	return errors.New("exit status 1")
}

func TestHiddenFailedCommandIsReported(t *testing.T) {
	for _, batch := range []bool{false, true} {
		serializer := &influx.Serializer{}
		require.NoError(t, serializer.Init())

		plugin := &Exec{
			UseBatchFormat: batch,
			serializer:     serializer,
			Log:            testutil.Logger{},
			runner:         hiddenFailingRunner{},
		}
		require.NoError(t, plugin.Connect())
		require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1), testutil.TestMetric(2)}), "batch=%v", batch)
	}
}
