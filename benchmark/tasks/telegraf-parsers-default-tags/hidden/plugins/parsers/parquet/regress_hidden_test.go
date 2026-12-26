package parquet

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenParquetTagColumnBeatsDefault(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testcases", "dense", "input.parquet"))
	require.NoError(t, err)

	p := &Parser{
		MeasurementColumn: "str_field",
		TagColumns:        []string{"tag"},
		TimestampColumn:   "timestamp",
		TimestampFormat:   "unix",
	}
	p.SetDefaultTags(map[string]string{"tag": "default", "dc": "east"})
	require.NoError(t, p.Init())

	metrics, err := p.Parse(data)
	require.NoError(t, err)
	require.NotEmpty(t, metrics)
	for _, m := range metrics {
		tag, found := m.GetTag("tag")
		require.True(t, found)
		require.NotEqual(t, "default", tag)
		dc, found := m.GetTag("dc")
		require.True(t, found)
		require.Equal(t, "east", dc)
	}
}
