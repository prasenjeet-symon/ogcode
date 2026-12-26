package openweathermap

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/config"
	"github.com/influxdata/telegraf/testutil"
)

func hiddenGather(t *testing.T, fetch string, ids []string) *testutil.Accumulator {
	t.Helper()

	weather, err := os.ReadFile("testdata/hidden_weather.json")
	require.NoError(t, err)
	forecast, err := os.ReadFile("testdata/hidden_forecast.json")
	require.NoError(t, err)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Query().Get("id"), "bad") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header()["Content-Type"] = []string{"application/json"}
		if strings.HasSuffix(r.URL.Path, "/forecast") {
			w.Write(forecast) //nolint:errcheck // test helper
			return
		}
		w.Write(weather) //nolint:errcheck // test helper
	}))
	t.Cleanup(server.Close)

	n := &OpenWeatherMap{
		AppID:           "noappid",
		CityID:          ids,
		Fetch:           []string{fetch},
		BaseURL:         server.URL,
		ResponseTimeout: config.Duration(5 * time.Second),
	}
	require.NoError(t, n.Init())

	var acc testutil.Accumulator
	_ = n.Gather(&acc)
	return &acc
}

func TestHiddenFailingCityDoesNotStopWeather(t *testing.T) {
	acc := hiddenGather(t, "weather", []string{"bad1", "524901"})
	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("weather"))
}

func TestHiddenFailingCityDoesNotStopForecast(t *testing.T) {
	acc := hiddenGather(t, "forecast", []string{"bad1", "2988507"})
	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("weather"))
}
