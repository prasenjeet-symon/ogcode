package cloudwatch

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenRejectedPutMetricDataIsReported(t *testing.T) {
	for _, code := range []int{http.StatusBadRequest, http.StatusForbidden} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(code)
			}))
			defer ts.Close()

			plugin := &CloudWatch{Namespace: "test", Log: testutil.Logger{}}
			require.NoError(t, plugin.Init())
			plugin.svc = cloudwatch.NewFromConfig(aws.Config{
				Region:           "us-east-1",
				Credentials:      credentials.NewStaticCredentialsProvider("key", "secret", ""),
				BaseEndpoint:     aws.String(ts.URL),
				RetryMaxAttempts: 1,
			})

			require.Error(t, plugin.Write([]telegraf.Metric{testutil.TestMetric(1)}))
		})
	}
}
