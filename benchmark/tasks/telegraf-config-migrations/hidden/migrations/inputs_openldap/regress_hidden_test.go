package inputs_openldap_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/inputs_openldap" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "tls", cfg: `
[[inputs.openldap]]
  host = "localhost"
  tls = "ldaps"
  ssl = "starttls"
`},
		{name: "ca", cfg: `
[[inputs.openldap]]
  host = "localhost"
  tls_ca = "/path/one.pem"
  ssl_ca = "/path/two.pem"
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
