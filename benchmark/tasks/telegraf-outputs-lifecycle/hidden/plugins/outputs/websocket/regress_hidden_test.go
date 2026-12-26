package websocket

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	w := &WebSocket{}
	require.NotPanics(t, func() { require.NoError(t, w.Close()) })
}
