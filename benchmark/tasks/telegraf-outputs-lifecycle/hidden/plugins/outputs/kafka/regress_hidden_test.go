package kafka

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	k := &Kafka{}
	require.NotPanics(t, func() { require.NoError(t, k.Close()) })
}
