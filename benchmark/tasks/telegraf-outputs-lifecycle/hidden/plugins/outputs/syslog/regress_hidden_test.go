package syslog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHiddenCloseWithoutConnect(t *testing.T) {
	s := &Syslog{}
	require.NoError(t, s.Init())
	require.NotPanics(t, func() { require.NoError(t, s.Close()) })
}
