package outputs_kinesis_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	_ "github.com/influxdata/telegraf/migrations/outputs_kinesis" // register migration
)

func TestHiddenConflictingSettingsRefused(t *testing.T) {
	tests := []struct {
		name string
		cfg  string
	}{
		{name: "key", cfg: `
[[outputs.kinesis]]
  partitionkey = "test_key"
  [outputs.kinesis.partition]
    key = "other_key"
    method = "static"
`},
		{name: "method", cfg: `
[[outputs.kinesis]]
  partitionkey = "test_key"
  [outputs.kinesis.partition]
    key = "test_key"
    method = "random"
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
