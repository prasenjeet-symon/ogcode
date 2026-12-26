Story: when no server/URL/socket is configured, a family of input plugins no longer falls back to the documented local default endpoint (they collect nothing or use an empty address).

| file | function | change | hidden test |
|---|---|---|---|
| phpfpm/phpfpm.go | Init | default URL fallback removed | TestHiddenPhpfpmDefaultWhenUnset |
| powerdns/powerdns.go | Gather | default socket branch removed | TestHiddenPowerdnsDefaultSocketWhenUnset |
| powerdns_recursor/powerdns_recursor.go | Init | default socket removed | TestHiddenPowerdnsRecursorDefaultWhenUnset |
| redis/redis.go | connect | default server removed | TestHiddenRedisDefaultServerWhenUnset |
| redis_sentinel/redis_sentinel.go | Init | default server removed | TestHiddenRedisSentinelDefaultWhenUnset |
| rethinkdb/rethinkdb.go | Gather | local server branch + var removed | TestHiddenRethinkDBDefaultServerWhenUnset |
| riak/riak.go | Gather | default server removed | TestHiddenRiakDefaultServerWhenUnset |
| sqlserver/sqlserver.go | Init | default connection string + const removed | TestHiddenSQLServerDefaultServerWhenUnset |
| zookeeper/zookeeper.go | Init | default server removed | TestHiddenZookeeperDefaultWhenUnset |
| tacacs/tacacs.go | Init | default server removed | TestHiddenTacacsDefaultWhenUnset |
| radius/radius.go | Init | default server removed | TestHiddenRadiusDefaultWhenUnset |
| ravendb/ravendb.go | Init | default URL + const removed | TestHiddenRavenDBDefaultWhenUnset |
| vault/vault.go | Init | default URL removed | TestHiddenVaultDefaultWhenUnset |
| supervisor/supervisor.go | Init | default URL removed | TestHiddenSupervisorDefaultWhenUnset |
| rabbitmq/rabbitmq.go | requestEndpoint | default URL + const removed | TestHiddenRabbitMQDefaultURLWhenUnset |

Removed from existing tests: zookeeper TestInit (whole function, plus now-unused imports) and the tacacs table case no_reqaddress_no_servers; both asserted the default server.
Fragile: powerdns/rethinkdb/riak/redis tests assume nothing listens on the default local ports/socket on the grading host; rabbitmq test dials localhost:15672 (result ignored).
