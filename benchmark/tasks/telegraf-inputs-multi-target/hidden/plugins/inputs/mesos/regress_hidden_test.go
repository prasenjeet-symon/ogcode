package mesos

import (
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func hiddenUnusedAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

func TestHiddenFailingMasterDoesNotStopOthers(t *testing.T) {
	m := Mesos{
		Log:     testutil.Logger{},
		Masters: []string{hiddenUnusedAddress(t), masterTestServer.Listener.Addr().String()},
		Timeout: 10,
	}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("mesos"))
}

func TestHiddenFailingSlaveDoesNotStopOthers(t *testing.T) {
	m := Mesos{
		Log:     testutil.Logger{},
		Slaves:  []string{hiddenUnusedAddress(t), slaveTestServer.Listener.Addr().String()},
		Timeout: 10,
	}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("mesos"))
}
