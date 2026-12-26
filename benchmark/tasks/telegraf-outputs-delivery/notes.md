# outputs-delivery

Story: a "failed delivery is not fatal" simplification was applied across outputs: HTTP outputs treat 4xx responses as success (only 5xx fails), and several non-HTTP outputs log a failed send instead of returning it, so Telegraf drops the batch. azure_monitor additionally marks every non-5xx rejection as permanently rejected (metrics dropped rather than retried).

| file | function | change | hidden test |
|---|---|---|---|
| amon/amon.go | Write | status check only fails on >=500 | amon TestHiddenRejectedWriteIsReported |
| arc/arc.go | Write | same | arc TestHiddenRejectedWriteIsReported |
| datadog/datadog.go | Write | same | datadog TestHiddenRejectedWriteIsReported |
| dynatrace/dynatrace.go | Write | same (400 was deliberately accepted before; tests use 401/403/404/413/500) | dynatrace TestHiddenRejectedWriteIsReported |
| http/http.go | write | same | http TestHiddenRejectedWriteIsReported |
| heartbeat/heartbeat.go | send | same (send() is called directly; Write itself only counts metrics) | heartbeat TestHiddenRejectedHeartbeatIsReported |
| azure_monitor/azure_monitor.go | send | `retryable` true only for >=500, so 401/403/404/429 are reported as permanently rejected and dropped | TestHiddenTransientRejectionKeepsMetrics |
| elasticsearch/elasticsearch.go | Write | bulk `res.Errors` no longer returns an error | TestHiddenRejectedBulkItemsAreReported |
| file/file.go | Write | per-metric write error logged, `return nil` | TestHiddenFailedFileWriteIsReported |
| graylog/graylog.go | Write | writer error logged, not returned | TestHiddenFailedSendIsReported |
| execd/execd.go | Write | stdin write error logged (batch and per-metric) | TestHiddenFailedPipeWriteIsReported |
| exec/exec.go | Write | runner error logged (batch and per-metric) | TestHiddenFailedCommandIsReported |
| cloudwatch/cloudwatch.go | Write | PutMetricData error logged | TestHiddenRejectedPutMetricDataIsReported |

13 source files, 13 plugin directories (target 15 not reached: graphite, cloud_pubsub, clarify, cratedb either have existing tests pinning the behaviour, no logger, or no offline-mockable client; event_hubs/adx/groundwork need non-HTTP mocks).

Removed from existing tests: http_test.go TestStatusCode table cases "1xx status is an error", "3xx status is an error", "4xx status is an error" (the `>= 500` check accepts them).

Fragile: heartbeat test calls the unexported send() directly; execd test replaces process.Stdin without starting a process; elasticsearch test relies on a mock server answering `/` and `/_bulk`.
