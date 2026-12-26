package inputs_statsd_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/inputs_statsd" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "datadog", cfg: `
[[inputs.statsd]]
  service_address = ":8125"
  parse_data_dog_tags = true
  datadog_extensions = false
`},
		{name: "datadog_reverse", cfg: `
[[inputs.statsd]]
  service_address = ":8125"
  parse_data_dog_tags = false
  datadog_extensions = true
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
