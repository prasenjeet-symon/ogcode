package outputs_remotefile_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/outputs_remotefile" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "trace", cfg: `
[[outputs.remotefile]]
  remote = "local"
  files = ["test"]
  trace = true
  log_level = "info"
`},
		{name: "trace_reverse", cfg: `
[[outputs.remotefile]]
  remote = "local"
  files = ["test"]
  trace = false
  log_level = "trace"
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
