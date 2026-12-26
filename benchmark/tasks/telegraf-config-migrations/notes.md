# config-migrations

Story: per-plugin config migrations used to refuse (error, no output) when a deprecated option and its replacement are both set with contradicting values; the planted regression removes that check in 15 migrations, so the deprecated value silently overwrites the explicit new one.

| file | what changed | hidden test |
|---|---|---|
| general_common_tls | ssl_* always overwrites tls_* | TestHiddenConflictingSettingsRefused (ca/cert/key) |
| global_agent | logtarget eventlog vs logformat no longer checked | same name, in package |
| inputs_consul | datacentre vs datacenter | same |
| inputs_elasticsearch | http_timeout vs timeout | same |
| inputs_gnmi | enable_tls vs tls_enable | same |
| inputs_http | bearer_token vs token_file | same |
| inputs_internet_speed | enable_file_download vs memory_saving_mode | same |
| inputs_kafka_consumer | connection_strategy defer vs startup_error_behavior | same |
| inputs_openldap | ssl/tls and ssl_ca/tls_ca | same |
| inputs_rabbitmq | name vs tags.name | same |
| inputs_statsd | parse_data_dog_tags vs datadog_extensions | same |
| outputs_kinesis | partitionkey / use_random_partitionkey vs partition.* | same |
| outputs_librato | source_tag vs template | same |
| outputs_remotefile | trace vs log_level | same |
| outputs_wavefront | host/port vs url | same |

Removed from existing tests (all asserted the conflict error): general_common_tls TestConflict, global_agent TestLogTargetEventlogCollision, inputs_consul TestDataCentreConflict, inputs_elasticsearch TestTimeoutConflict, inputs_gnmi TestEnableTLSConflict, inputs_http TestBearerToken, inputs_internet_speed TestEnableFileDownloadConflict, inputs_kafka_consumer TestStartupErrorBehaviorConflict, inputs_rabbitmq TestNameConflict, outputs_kinesis TestPartitionKeyConflict + TestPartitionMethodConflict. The other five packages had no conflict test.

Fragile: hidden tests assert only error/empty output/zero count, not message text. global_agent site also drops the now-unused logformat parsing (~14 lines).
