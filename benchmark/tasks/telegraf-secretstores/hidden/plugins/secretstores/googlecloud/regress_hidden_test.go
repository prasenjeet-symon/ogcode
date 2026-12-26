package googlecloud

import (
	"testing"
	"time"

	"cloud.google.com/go/auth"
	"github.com/stretchr/testify/require"
)

func TestHiddenResolverIsDynamic(t *testing.T) {
	plugin := &GoogleCloud{
		credentials: auth.NewCredentials(&auth.CredentialsOptions{
			TokenProvider: mockTokenProvider{
				token: &auth.Token{Value: "hidden-token", Expiry: time.Now().Add(time.Hour)},
			},
		}),
	}

	resolver, err := plugin.GetResolver("token")
	require.NoError(t, err)
	value, dynamic, err := resolver()
	require.NoError(t, err)
	require.Equal(t, "hidden-token", string(value))
	require.True(t, dynamic)
}
