package general_common_tls_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/general_common_tls" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "ca", cfg: `
[[inputs.dummy]]
  servers = ["tcp://127.0.0.1:1883"]
  tls_ca = "foo.pem"
  ssl_ca = "bar.pem"
`},
		{name: "cert", cfg: `
[[inputs.dummy]]
  servers = ["tcp://127.0.0.1:1883"]
  tls_cert = "foo.pem"
  ssl_cert = "bar.pem"
`},
		{name: "key", cfg: `
[[inputs.dummy]]
  servers = ["tcp://127.0.0.1:1883"]
  tls_key = "foo.pem"
  ssl_key = "bar.pem"
`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, n, err := config.ApplyMigrations([]byte(tt.cfg))
			require.Error(t, err)
			require.Empty(t, output)
			require.Zero(t, n)
		})
	}
}
