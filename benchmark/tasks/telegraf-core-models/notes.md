# core-models

**Story.** Both buffer implementations' `EndTransaction` were "tidied" to refresh the `buffer_size` gauge with a single `defer b.BufferSize.Set(int64(b.length()))` placed right after the lock (which also looks like it covers the disk buffer's early-return path). Go evaluates deferred call arguments immediately, so the gauge is set to the length *before* the transaction's accepted/rejected metrics are removed, and `internal_write buffer_size` lags one flush behind until the next `Add`.

| file | function | what changed | pinned by |
|---|---|---|---|
| models/buffer_mem.go | `(*MemoryBuffer).EndTransaction` | trailing `BufferSize.Set(length())` replaced by an early `defer BufferSize.Set(int64(b.length()))` (arg evaluated pre-write; `length()` still includes `batchSize`) | TestHiddenMemoryBufferSizeGaugeAfterSuccessfulWrite, TestHiddenMemoryBufferSizeGaugeAfterPartialWrite, TestHiddenRunningOutputBufferSizeGaugeAfterFlush/memory |
| models/buffer_disk.go | `(*DiskBuffer).EndTransaction` | same: early `defer` with eagerly evaluated `length()` (pre-mask, pre-truncate) | TestHiddenDiskBufferSizeGaugeAfterSuccessfulWrite, TestHiddenDiskBufferSizeGaugeAfterPartialWrite, TestHiddenRunningOutputBufferSizeGaugeAfterFlush/disk_write_through |

**Removed from existing tests:** nothing. No existing test reads the `buffer_size` stat (heartbeat's test sets the selfstat itself).

**Cross-effects checked:** only `inputs.internal` (selfstat gather) and `outputs.heartbeat` read the gauge in non-test code. Ran `go test -short -count=1 ./models ./agent ./config` on the broken tree without the hidden tests: all ok.

**Fragile / notes:** pristine disk buffer does not refresh the gauge on its early-return path (mask not starting at offset 0); hidden tests deliberately use front-contiguous accept/reject so they only exercise the truncation path. A fix that also refreshes the gauge on that path (e.g. a deferred closure) passes too. Hidden tests use unique `_id` tags and unregister the stat in cleanup, so the shared selfstat registry does not leak between tests.
