package inputs_rabbitmq_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/inputs_rabbitmq" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "name", cfg: `
[[inputs.rabbitmq]]
  url = "http://localhost:15672"
  name = "production"
  [inputs.rabbitmq.tags]
    name = "staging"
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
