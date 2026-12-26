package socket_writer

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	sw := &SocketWriter{}
	require.NotPanics(t, func() { require.NoError(t, sw.Close()) })
}
