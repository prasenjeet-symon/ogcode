package docker

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenResolverHonorsDynamic(t *testing.T) {
	testdir, err := filepath.Abs("testdata")
	require.NoError(t, err)

	for _, dynamic := range []bool{true, false} {
		plugin := &Docker{ID: "hidden", Path: testdir, Dynamic: dynamic}
		require.NoError(t, plugin.Init())

		resolver, err := plugin.GetResolver("secret-file-1")
		require.NoError(t, err)
		value, isDynamic, err := resolver()
		require.NoError(t, err)
		require.Equal(t, "IWontTell", string(value))
		require.Equal(t, dynamic, isDynamic)
	}
}
