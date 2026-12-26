package config_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
)

func hiddenLoadMemcached(t *testing.T, body string) *MockupInputPlugin {
	t.Helper()

	backup := config.NonStrictEnvVarHandling
	config.NonStrictEnvVarHandling = false
	defer func() { config.NonStrictEnvVarHandling = backup }()

	c := config.NewConfig()
	require.NoError(t, c.LoadConfigData([]byte("[[inputs.memcached]]\n"+body+"\n"), config.EmptySourcePath))
	require.Len(t, c.Inputs, 1)
	plugin, ok := c.Inputs[0].Input.(*MockupInputPlugin)
	require.Truef(t, ok, "plugin is of wrong type %T", c.Inputs[0].Input)
	return plugin
}

func TestHiddenEnvEmptyButSetBraced(t *testing.T) {
	t.Setenv("HIDDEN_EMPTY_VALUE", "")
	plugin := hiddenLoadMemcached(t, `  servers = ["host${HIDDEN_EMPTY_VALUE}name"]`)
	require.Equal(t, []string{"hostname"}, plugin.Servers)
}

func TestHiddenEnvEmptyButSetUnbraced(t *testing.T) {
	t.Setenv("HIDDEN_EMPTY_VALUE", "")
	plugin := hiddenLoadMemcached(t, `  command = "run $HIDDEN_EMPTY_VALUE"`)
	require.Equal(t, "run ", plugin.Command)
}

func TestHiddenEnvEmptyButSetNoDefaultWhenSet(t *testing.T) {
	t.Setenv("HIDDEN_EMPTY_VALUE", "")
	plugin := hiddenLoadMemcached(t, `  servers = ["a${HIDDEN_EMPTY_VALUE-fallback}", "b${HIDDEN_SURELY_UNSET_VALUE-fallback}"]`)
	require.Equal(t, []string{"a", "bfallback"}, plugin.Servers)
}

func TestHiddenEnvEmptyButSetSatisfiesRequired(t *testing.T) {
	t.Setenv("HIDDEN_EMPTY_VALUE", "")
	plugin := hiddenLoadMemcached(t, `  command = "x${HIDDEN_EMPTY_VALUE?must be defined}y"`)
	require.Equal(t, "xy", plugin.Command)
}

func TestHiddenEnvEmptyButSetAlternative(t *testing.T) {
	t.Setenv("HIDDEN_EMPTY_VALUE", "")
	plugin := hiddenLoadMemcached(t, `  command = "${HIDDEN_EMPTY_VALUE+defined}"`)
	require.Equal(t, "defined", plugin.Command)
}

func TestHiddenRemoteConfigEmptyControllerToken(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/toml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("[agent]\n"))
	}))
	defer ts.Close()

	t.Setenv("TELEGRAF_CONTROLLER_TOKEN", "")
	t.Setenv("INFLUX_TOKEN", "hidden-influx-credential")

	data, remote, err := config.LoadConfigFile(ts.URL)
	require.NoError(t, err)
	require.True(t, remote)
	require.Equal(t, "[agent]\n", string(data))

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, auth)
	for _, a := range auth {
		require.NotContains(t, a, "hidden-influx-credential")
		require.False(t, strings.HasPrefix(a, "Token"), "unexpected authorization %q", a)
	}
}

func TestHiddenRemoteConfigControllerTokenPrecedence(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("[agent]\n"))
	}))
	defer ts.Close()

	t.Setenv("TELEGRAF_CONTROLLER_TOKEN", "hidden-controller-credential")
	t.Setenv("INFLUX_TOKEN", "hidden-influx-credential")

	_, _, err := config.LoadConfigFile(ts.URL)
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"Bearer hidden-controller-credential"}, auth)
}
