package vault

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
)

func TestHiddenResolverIsDynamic(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":{"foo":"bar"}}`)
		}))
	defer server.Close()

	plugin := &Vault{
		ID:         "hidden",
		Address:    server.URL,
		MountPath:  "secret",
		SecretPath: "telegraf",
		Engine:     "kv-v1",
		Token:      config.NewSecret([]byte("SomeToken")),
	}
	require.NoError(t, plugin.Init())

	resolver, err := plugin.GetResolver("foo")
	require.NoError(t, err)
	value, dynamic, err := resolver()
	require.NoError(t, err)
	require.Equal(t, "bar", string(value))
	require.True(t, dynamic)
}
