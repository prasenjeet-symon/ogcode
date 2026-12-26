package avro

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenAvroParsedTagBeatsDefault(t *testing.T) {
	p := &Parser{
		Format:      "json",
		Measurement: "m",
		Tags:        []string{"host"},
		Fields:      []string{"value"},
		Schema: `{"type":"record","name":"R","fields":[` +
			`{"name":"host","type":"string"},{"name":"value","type":"double"}]}`,
		DefaultTags: map[string]string{"host": "default", "dc": "east"},
		Log:         testutil.Logger{},
	}
	require.NoError(t, p.Init())

	metrics, err := p.Parse([]byte(`{"host":"web1","value":1.5}`))
	require.NoError(t, err)
	require.Len(t, metrics, 1)
	require.Equal(t, map[string]string{"host": "web1", "dc": "east"}, metrics[0].Tags())
}
