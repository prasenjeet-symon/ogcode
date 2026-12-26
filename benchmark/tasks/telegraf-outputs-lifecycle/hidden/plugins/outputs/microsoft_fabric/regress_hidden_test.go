package microsoft_fabric

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	m := &MicrosoftFabric{
		ConnectionString: "Endpoint=sb://example.invalid/;SharedAccessKeyName=a;SharedAccessKey=b;EntityPath=c",
		Timeout:          config.Duration(time.Second),
		Log:              testutil.Logger{},
	}
	require.NoError(t, m.Init())
	require.NotPanics(t, func() { require.NoError(t, m.Close()) })
}
