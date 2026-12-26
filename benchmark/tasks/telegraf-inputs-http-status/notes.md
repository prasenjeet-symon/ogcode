# inputs-http-status
Story: HTTP-polling inputs (a-d) dropped or narrowed their response status check, so an error status with a well-formed body is parsed as data and no error is reported.

| file | function | change | hidden test |
|---|---|---|---|
| activemq/activemq.go | fetch | status check removed | TestHiddenErrorStatusIsFailure |
| apache/apache.go | gatherURL | removed | TestHiddenErrorStatusIsFailure |
| aurora/aurora.go | gatherRole | any non-200 -> follower, no error | not graded (see below) |
| aurora/aurora.go | gatherScheduler | error only for >=500 | TestHiddenVarsErrorStatusIsFailure |
| bind/json_stats.go | readStatsJSON | removed (net/http import dropped) | TestHiddenJSONErrorStatusIsFailure |
| bind/xml_stats_v2.go | readStatsXMLv2 | removed | TestHiddenXMLv2ErrorStatusIsFailure |
| bind/xml_stats_v3.go | readStatsXMLv3 | removed | TestHiddenXMLv3ErrorStatusIsFailure |
| burrow/burrow.go | getResponse | removed | TestHiddenErrorStatusIsFailure |
| clickhouse/clickhouse.go | execQuery | `>= 300` -> `>= 500` | TestHiddenErrorStatusIsFailure (404) |
| consul_agent/consul_agent.go | loadJSON | removed | TestHiddenErrorStatusIsFailure |
| couchdb/couchdb.go | gather | removed | TestHiddenErrorStatusIsFailure |
| dcos/client.go | doGet | only 401 is an error (2xx check dropped) | TestHiddenErrorStatusIsFailure (404, 500) |
| logstash/logstash.go | getJSONObject-style fetch | status check removed | TestHiddenErrorStatusIsFailure |
| mailchimp/chimp_api.go | chimpAPI.runChimp | removed | TestHiddenErrorStatusIsFailure |
| monit/monit.go | Gather | only 401 is an error | TestHiddenErrorStatusIsFailure (500) |
| nomad/nomad.go | loadJSON | removed | TestHiddenErrorStatusIsFailure |
| raindrops/raindrops.go | gatherURL | removed | TestHiddenErrorStatusIsFailure |
| redfish/redfish.go | getData | only 401 is an error | TestHiddenErrorStatusIsFailure (500) |
| solr/solr.go | query | removed | TestHiddenErrorStatusIsFailure |
| tengine/tengine.go | gatherURL | removed | TestHiddenErrorStatusIsFailure |
| tomcat/tomcat.go | Gather | removed | TestHiddenErrorStatusIsFailure |


Nothing removed from existing tests. The narrowed variants (aurora scheduler, clickhouse, dcos, monit, redfish) exist because existing tests pin 401/503/5xx statuses or error text. Candidates left alone because existing tests pin them: neptune_apex, prometheus.
Spread: 20 source files in 18 plugin directories (bind has three files, aurora has two sites in one file).
Dropped ctrlx_datalayer: narrowing its check made existing tests flood the retry loop with connections (ephemeral-port exhaustion on the machine).
Fragile: raindrops test sets the unexported httpClient.

Not graded: the gatherRole site. The prompt describes an error status whose body is parsed as data; a
404 from the role endpoint produces no metrics at all, so a test for it asserted something the prompt
never says. The 2026-12-19 pilot showed it: both agents fixed all 20 files and failed only that test.
The test was removed; the regression stays in the tree (so the fixture, and ogcode's index of it, are
unchanged) as one more latent bug no task asks about. The reference still restores it.
