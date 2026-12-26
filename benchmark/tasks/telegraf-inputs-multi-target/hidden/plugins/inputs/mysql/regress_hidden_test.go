package mysql

import (
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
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

func TestHiddenEveryFailingServerIsReported(t *testing.T) {
	var servers []*config.Secret
	for i := 0; i < 3; i++ {
		dsn := fmt.Sprintf("root@tcp(%s)/?timeout=1s", hiddenUnusedAddress(t))
		secret := config.NewSecret([]byte(dsn))
		servers = append(servers, &secret)
	}
	m := &Mysql{Servers: servers}

	var acc testutil.Accumulator
	_ = m.Gather(&acc)

	require.Len(t, acc.Errors, 3)
}
