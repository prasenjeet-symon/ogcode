package prometheus

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenSampleCountRejectsNegative(t *testing.T) {
	for _, v := range []interface{}{int64(-3), -3.0} {
		_, ok := SampleCount(v)
		require.False(t, ok, "%T", v)
	}
	c, ok := SampleCount(int64(3))
	require.True(t, ok)
	require.Equal(t, uint64(3), c)
	c, ok = SampleCount(3.0)
	require.True(t, ok)
	require.Equal(t, uint64(3), c)
}
