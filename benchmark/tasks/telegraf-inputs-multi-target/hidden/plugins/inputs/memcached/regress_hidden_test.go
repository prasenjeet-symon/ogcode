package memcached

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func hiddenServeStats(t *testing.T, l net.Listener) {
	t.Helper()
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
				c.Write([]byte("STAT uptime 166\r\nSTAT curr_items 3\r\nEND\r\n")) //nolint:errcheck // test helper
			}(conn)
		}
	}()
}

func TestHiddenFailingServerDoesNotStopOthers(t *testing.T) {
	unused, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	bad := unused.Addr().String()
	require.NoError(t, unused.Close())

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	hiddenServeStats(t, l)

	m := &Memcached{Servers: []string{bad, l.Addr().String()}}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("memcached"))
}

func TestHiddenFailingSocketDoesNotStopOthers(t *testing.T) {
	dir, err := os.MkdirTemp("", "mc")
	require.NoError(t, err)
	defer os.RemoveAll(dir)

	l, err := net.Listen("unix", filepath.Join(dir, "good.sock"))
	require.NoError(t, err)
	defer l.Close()
	hiddenServeStats(t, l)

	m := &Memcached{UnixSockets: []string{filepath.Join(dir, "missing.sock"), filepath.Join(dir, "good.sock")}}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("memcached"))
}
