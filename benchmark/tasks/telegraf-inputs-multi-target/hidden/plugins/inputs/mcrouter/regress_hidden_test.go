package mcrouter

import (
	"bufio"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingServerDoesNotStopOthers(t *testing.T) {
	unused, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	bad := unused.Addr().String()
	require.NoError(t, unused.Close())

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
					return
				}
				c.Write([]byte("STAT uptime 166\r\nSTAT num_servers 1\r\nEND\r\n")) //nolint:errcheck // test helper
			}(conn)
		}
	}()

	m := &Mcrouter{Servers: []string{"tcp://" + bad, "tcp://" + l.Addr().String()}}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("mcrouter"))
}
