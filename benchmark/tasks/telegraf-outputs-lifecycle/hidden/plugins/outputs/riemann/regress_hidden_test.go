package riemann

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	r := &Riemann{}
	require.NotPanics(t, func() { require.NoError(t, r.Close()) })
}
