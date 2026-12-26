//go:build darwin || linux || windows

package os

import (
	"testing"

	"github.com/99designs/keyring"
	"github.com/stretchr/testify/require"
)

func TestHiddenResolverHonorsDynamic(t *testing.T) {
	for _, dynamic := range []bool{true, false} {
		plugin := &OS{
			ID:      "hidden",
			Dynamic: dynamic,
			ring:    keyring.NewArrayKeyring([]keyring.Item{{Key: "foo", Data: []byte("bar")}}),
		}

		resolver, err := plugin.GetResolver("foo")
		require.NoError(t, err)
		value, isDynamic, err := resolver()
		require.NoError(t, err)
		require.Equal(t, "bar", string(value))
		require.Equal(t, dynamic, isDynamic)
	}
}
