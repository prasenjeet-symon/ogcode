# inputs-source-tags

Story: the host tag taken from a configured address is now built by trimming ":port" off the address text instead of parsing it, so a bracketed IPv6 literal keeps its brackets ("[::1]" instead of "::1"). Ordinary hostnames/IPv4 are unaffected, so existing tests stay green.

| file | function | change | hidden test |
|---|---|---|---|
| graylog/graylog.go | gatherServer | server tag = Host with ":port" trimmed | graylog TestHiddenServerTagIPv6Literal |
| icinga2/icinga2.go | gatherObjects | server tag trimmed instead of Hostname() | icinga2 TestHiddenServerTagIPv6Literal |
| jenkins/jenkins.go | initialize | source = Host trimmed | jenkins TestHiddenSourceTagIPv6Literal |
| hddtemp/hddtemp.go | Gather | source trimmed from address | hddtemp TestHiddenSourceTagIPv6Literal |
| fritzbox/fritzbox.go | 7 gatherers via new deviceHost helper | source tag trimmed | fritzbox TestHiddenSourceTagIPv6Literal |
| jti_openconfig_telemetry/jti_openconfig_telemetry.go | Start | device tag (grpcServer) trimmed | jti TestHiddenDeviceTagIPv6Literal |

Nothing removed from existing tests.
Caveats: tests reach 127.0.0.1 servers through the IPv4-mapped literal [::ffff:127.0.0.1] (Go dials it as IPv4), so no IPv6 loopback is needed. Hidden tests reuse existing in-package helpers (genMockGrayLog, icinga2ServiceResponse, newMockFetcher, mockServer, cfg, fritzbox testdata/testcases/device). Territory only has 6 source files (6 dirs); gnmi was dropped because its hidden test could hang on a dial; haproxy/kibana/ipmi_sensor/http_response tags were tried but their tests pin the current values.
