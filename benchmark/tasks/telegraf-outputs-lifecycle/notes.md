Story: the "nothing to close" guards in the Close methods of ten output plugins were dropped as redundant, so Close on a never-connected (or failed-to-connect) output panics.

| file | function | change | hidden test |
|---|---|---|---|
| kafka/kafka.go | Close | nil producer guard removed | kafka TestHiddenCloseWithoutConnect |
| quix/quix.go | Close | nil producer guard removed | quix same |
| riemann/riemann.go | Close | nil client guard removed | riemann same |
| socket_writer/socket_writer.go | Close | nil Conn guard removed | same |
| syslog/syslog.go | Close | nil Conn guard removed | same |
| websocket/websocket.go | Close | nil conn guard removed | same |
| stackdriver/stackdriver.go | Close | nil client guard removed | same |
| microsoft_fabric/event_stream.go | Close | nil client guard removed (reached via MicrosoftFabric.Close after Init with an EventStream string) | TestHiddenCloseWithoutConnect via plugin |
| opentelemetry/client_grpc.go | Close | nil conn guard removed (reached via OpenTelemetry.Close after a Connect that fails on a bad CA path) | TestHiddenCloseAfterFailedConnect via plugin |
| postgresql/postgresql.go | Close | nil db guard removed | TestHiddenCloseAfterFailedConnect (Init, Connect to 127.0.0.1:1 fails, Close) |

Removed from existing tests: syslog TestCases and its testcases/ directory (the only case closes the output twice; unused imports dropped); websocket TestWebSocket_Close (it closes the output twice and the dropped guard is what made that safe). remotefile was tried and dropped because most of its tests close twice. Fragile: postgresql test relies on connection refused on 127.0.0.1:1 (fast). Only 10 sites; the range had no more guarded Close methods.
