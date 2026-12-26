Story: inputs that poll several targets used to record each target's error and carry on; now the loop over targets (some were goroutine fan-outs, now sequential) returns on the first failure, so later healthy targets are never collected and the error isn't reported through the accumulator.

| file | function | change | hidden test |
|---|---|---|---|
| leofs/leofs.go | Gather | return on first failing server | leofs TestHiddenFailingServerDoesNotStopOthers (fake snmpwalk shell script) |
| marklogic/marklogic.go | Gather | same | marklogic TestHiddenFailingHostDoesNotStopOthers |
| mcrouter/mcrouter.go | Gather | same | mcrouter TestHiddenFailingServerDoesNotStopOthers (fake TCP server) |
| memcached/memcached.go | Gather | same, both server and unix-socket loops | memcached ...ServerDoesNotStopOthers, ...SocketDoesNotStopOthers |
| mesos/mesos.go | Gather | same, masters and slaves loops | mesos ...MasterDoesNotStopOthers, ...SlaveDoesNotStopOthers |
| mysql/mysql.go | Gather | same | mysql TestHiddenEveryFailingServerIsReported (3 refused ports, expects 3 errors; no healthy fake MySQL available) |
| nginx, nginx_plus, nginx_sts, nginx_vts | Gather | same | each TestHiddenFailingURLDoesNotStopOthers |
| nsq/nsq.go | Gather | same | nsq TestHiddenFailingEndpointDoesNotStopOthers |
| opensearch_query/opensearch_query.go | Gather | same, per aggregation (queries, not hosts) | TestHiddenFailingAggregationDoesNotStopOthers (fake HTTP server) |
| openweathermap/openweathermap.go | Gather | same, weather and forecast loops | two tests, one per fetch kind |

Removed from existing tests: nothing. Dropped candidates: ntpq and neptune_apex (existing tests already cover the case), nginx_plus_api and mongodb (per-target error handling is internal / log-only), others in range have a single target. 13 files, below the 15 target; the l-o range has only ~15 multi-target pollers.
Fragile: leofs test needs /bin/sh (skipped on Windows); memcached socket test uses os.MkdirTemp short path; openweathermap tests read testdata copies of existing sample responses.
