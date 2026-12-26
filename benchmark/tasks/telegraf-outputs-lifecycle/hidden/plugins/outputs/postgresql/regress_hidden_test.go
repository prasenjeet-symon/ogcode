package postgresql

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenCloseAfterFailedConnect(t *testing.T) {
	p := newPostgresql()
	p.Connection = config.NewSecret([]byte("host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=2"))
	p.Logger = testutil.Logger{}
	require.NoError(t, p.Init())
	require.Error(t, p.Connect())
	require.NotPanics(t, func() { require.NoError(t, p.Close()) })
}
