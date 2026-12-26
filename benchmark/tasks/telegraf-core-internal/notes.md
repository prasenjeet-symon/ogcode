# core-internal

Story: the gzip decoder's over-limit check was "tidied" from `n == max` to `n > max`, which reads naturally ("exceeds") but can never be true because `io.CopyN` stops at exactly `max` bytes. Gzip payloads under ~1 MB compressed (the small, non-parallel path) that inflate past `max_decompression_size` are therefore silently truncated to the limit and passed on instead of being rejected.

| file | function | change | pinned by |
|---|---|---|---|
| internal/content_coding.go | `(*GzipDecoder).decodeSmall` | `n == d.maxDecompressionSize` -> `n > d.maxDecompressionSize` | TestHiddenGzipDecodeOneByteOverLimit, TestHiddenGzipDecodeFarOverLimit, TestHiddenContentDecoderGzipOverLimit, TestHiddenAutoDecoderGzipOverLimit, TestHiddenGzipDecodeRecoversAfterOversize (TestHiddenGzipDecodeUnderLimit is a sanity case that passes on both) |

Removed from existing tests: nothing (no existing gzip over-limit test; the zlib one is untouched; decodeBig, zlib and zstd are untouched).

Boundary: decoded size exactly == limit is deliberately NOT pinned (pristine rejects it, a `CopyN(max+1)` + `n > max` fix accepts it; both pass).

Cross-effect check — importers of the decoder, all green on the broken tree with `go test -short -count=1`:
./internal ./plugins/common/socket ./plugins/inputs/socket_listener ./plugins/inputs/amqp_consumer ./plugins/inputs/cloud_pubsub ./plugins/outputs/cloud_pubsub ./plugins/outputs/file ./plugins/outputs/remotefile ./plugins/outputs/graylog ./plugins/inputs/firehose
(firehose/socket stream use the GzipReader, unchanged; listed for completeness.)

Fragile: none known; tests are pure in-memory, sub-ms.
