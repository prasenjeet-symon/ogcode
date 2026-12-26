package file

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/serializers/influx"
	"github.com/influxdata/telegraf/testutil"
)

type hiddenFailingWriter struct{}

func (hiddenFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("disk full")
}

func TestHiddenFailedFileWriteIsReported(t *testing.T) {
	serializer := &influx.Serializer{}
	require.NoError(t, serializer.Init())

	plugin := &File{Files: []string{"stdout"}, CompressionLevel: -1, Log: testutil.Logger{}}
	plugin.SetSerializer(serializer)
	require.NoError(t, plugin.Init())
	plugin.writer = hiddenFailingWriter{}

	require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1)}))
}
