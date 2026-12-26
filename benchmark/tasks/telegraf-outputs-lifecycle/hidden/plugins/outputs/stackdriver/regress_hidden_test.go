package stackdriver

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	s := &Stackdriver{}
	require.NotPanics(t, func() { require.NoError(t, s.Close()) })
}
