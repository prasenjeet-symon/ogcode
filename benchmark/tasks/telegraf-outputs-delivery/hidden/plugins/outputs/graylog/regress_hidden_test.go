package graylog

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/testutil"
)

type hiddenFailingWriter struct{}

func (hiddenFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("connection reset")
}

func TestHiddenFailedSendIsReported(t *testing.T) {
	plugin := &Graylog{Log: testutil.Logger{}}
	plugin.writer = hiddenFailingWriter{}

	require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1)}))
}
