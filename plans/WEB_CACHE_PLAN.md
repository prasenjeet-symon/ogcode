# Plan: web cache for deep search and page fetch (TTL + persistence)

Status: DRAFT (nothing implemented yet)
Owner: build agent
Scope: `internal/search`, `internal/webcache` (new), `internal/tool`, `internal/server`, `internal/session`, `internal/db`, `web/src/pages/settings/search.tsx`

## Goal

A repeated research question should be fast and cheap. Today the second run of the
same `deep_search` pays for the same web searches, the same page fetches **and** the
same two LLM calls. We want:

1. **Search-results cache** — same query + limit + provider ⇒ no HTTP/browser work.
2. **Page-content cache** — same URL ⇒ no fetch, shared by `fetch_page` and the
   deep-search pipeline.
3. **Answer cache** — same deep-search question (+ model + provider + day) ⇒ the stored
   synthesis comes back in milliseconds instead of two LLM round trips.
4. Proper **TTL** per kind, **bounded** size, **survives restarts**, clearable from
   Settings, overridable by env.

Non-goal: caching errors, empty results, or anything user-private. v1 caches only
public web content and agent-produced syntheses of it.

## Current state (as of v0.58.0, `f3676e0`)

### What already exists — and what is wrong with it

`internal/search/native.go:1249-1284` defines a generic `ttlCache[T]`:
`entries map[string]ttlEntry[T]`, `expiresAt` computed from a relative TTL on `set`,
lazy delete on expiry in `get`.

Problems:

- **No size cap.** An unbounded map in a long-lived server. Every unique query and
  every unique URL ever fetched stays resident until it happens to be read again
  after expiry. This is a real leak, not a theoretical one.
- **Per-backend, per-process, memory only.** Four backends each hold their own pair
  (`native.go:44-50`, `chromium.go:46-47`, `safari.go:49-50`, `tavily.go:29-30`), so:
  - a restart loses everything;
  - a provider switch loses everything (see next point);
  - `web_search` and the deep-search pipeline cannot share entries with each other
    across backends.
- **Thrown away on provider change.** `internal/server/config_routes.go:339-342` calls
  `s.searchSwitch.Set(buildSearchBackend(&incoming))` whenever provider/key/browser
  changes. The comment at 315-317 explains that slider tweaks avoid this on purpose —
  but a provider edit silently discards the entire warm cache. A cache **above**
  `SwitchableBackend` fixes this.
- **Fixed 10-minute TTL** (`nativeCacheTTL`, `native.go:62-65`) for both search and
  page content — far too short for a page, and unconfigurable.
- **Nothing caches the answer.** The two LLM calls (rank + synthesize,
  `internal/agent/search_pipeline.go:149,157`) are the dominant cost of a deep search
  and are re-run every time.

### Composition the cache must slot into

- `search.Backend` (`internal/search/backend.go:42-52`) — `Name()`,
  `Search(ctx, query, limit) ([]SearchResult, error)`, `FetchPage(ctx, url) (PageContent, error)`.
  `SearchResult` 12-23, `PageContent` 25-33 (`URL, Title, Text string; Truncated bool; Provider string`).
- `withProvider` (`backend.go:65-78`) fills only empty provider stamps — safe over
  restored results, which is why cached payloads must be **copies** (a JSON round trip
  guarantees that).
- `fallbackBackend.Search` (`backend.go:158-208`) falls through on error *and* on empty,
  and rewrites `Provider` to a label like `"safari (native fallback)"`. Again: never
  hand out the same slice we cached.
- `BuildBackend(provider, tavilyAPIKey, browser string)` (`internal/search/build.go:33-60`)
  — takes plain strings, deliberately not a config struct, so `internal/search` never
  imports `internal/session`. Keep that boundary.
- `SwitchableBackend` (`internal/search/switchable.go`) — stable wrapper the tools and
  the pipeline hold; `Set` swaps the inner backend.
- Wiring: `internal/server/server.go:485-523` builds the switchable, registers
  `tool.WebSearchTool{Bridge: sw}` / `tool.FetchPageTool{Bridge: sw}` and sets
  `Search: searchBackend` on the LoopRunner (592). Headless equivalent:
  `internal/cli/run.go:310-337` and `:370`.
- `tool.DeepSearchTool` (`internal/tool/deep_search.go`) — `Parameters` at 35-50
  currently offers only `query` + `context`; `Execute` 52-85 builds
  `fullQuery = query + "\n\nAdditional context: " + context` and calls
  `Run(searchCtx, fullQuery, dir, model, provider)`.

### Config + DB

- `internal/session/search_store.go` — `SearchConfig` (47-64), `normalise()` (69-78),
  `clampInt` (83-94, **0/negative means "unset" → default**), `GetSearchConfig`
  (101-128, single-row `id = 1`), `SetSearchConfig` (132-157, upsert).
  A column present in the table but missing from the `SELECT`/`Scan` pair is a silent
  runtime failure — add both together.
- `internal/db/db.go` — one embedded migration set applied to both `~/.ogcode/config.db`
  (global, where search config lives) and each project's `.ogcode/ogcode.db`.
  Highest migration is `073_session_search.sql`; **next free is `074`**. 021 and 057 are
  gaps — do not reuse them.
- Server holds `s.globalDB`, already used for search config / permissions / model prefs.

## Design

### 1. New leaf package `internal/webcache`

Two levels behind one API:

```
L1  in-memory LRU   map[key]entry, entries + bytes caps, absolute expiresAt
L2  SQLite table    web_cache in config.db, swept on a ticker
```

```go
type Kind string
const (KindSearch Kind = "search"; KindPage Kind = "page"; KindAnswer Kind = "answer")

type Clock func() time.Time

type Config struct {
    Enabled bool
    TTLs    map[Kind]time.Duration   // resolved by the caller from config/env
    L1Entries, L1Bytes int
    L2Rows,    L2Bytes int64
}

type Stats struct { Entries, Bytes int64; Hits, Misses, Evictions int64 }

func Open(database *sql.DB, cfg Config) (*Cache, error)
func (c *Cache) Get(kind Kind, key string) (body []byte, ok bool)
func (c *Cache) Put(kind Kind, key string, body []byte) error
func (c *Cache) Delete(kind Kind, key string) error
func (c *Cache) Clear() (deleted int64, err error)
func (c *Cache) Stats() Stats
func (c *Cache) Sweep(now time.Time) (deleted int64, err error)
func (c *Cache) Close() error

// context flag: skip reads, still write
func Bypass(ctx context.Context) context.Context
func IsBypass(ctx context.Context) bool
```

Rules the implementation must honour:

- **Payloads are `[]byte` only.** Every `Get` returns bytes the caller unmarshals into
  a fresh struct; every `Put` marshals. This kills the aliasing hazard created by
  `fallbackBackend` mutating `Provider` on slices it returns.
- **Absolute expiry everywhere.** L1 stores `expiresAt`, never a duration. A promotion
  from L2 copies the original `expires_at` — a promotion never extends life, otherwise
  a hot key would never expire.
- **Only successes get cached.** The decorator and the answer cache check the error and
  the emptiness first. Never cache `context.Canceled`, never cache an empty result set,
  never cache a page with an empty body.
- **Bounded on both levels.** L1 evicts LRU when entries or bytes exceed the cap. L2
  sweeps by `expires_at` on a ticker (default every 10 min) and at boot, then trims
  oldest-first if it is still over the row/byte budget.
- **Nil-safe.** `*Cache == nil` means caching is disabled; every method tolerates a nil
  receiver so wiring can stay unconditional.
- Failures are logged at `Warn` and swallowed: a broken cache must never fail a search.
  A failed L2 write must not prevent the L1 entry from serving.

### 2. Keys

`web_cache.key` holds `hex(sha256(kind + "\x00" + canonicalKey))`; the canonical key is
never stored (queries are user text — keep them out of the DB). Canonical forms:

| Kind | Canonical key |
|---|---|
| `search` | `provider + "\x00" + collapse(query) + "\x00" + limit` |
| `page` | normalised URL: trim, drop `#fragment`, `strings.TrimRight(u, "/")` — same shape as `dedupKey` (`native.go:1227`) so identical URLs collapse identically |
| `answer` | `fullQuery + "\x00" + model + "\x00" + provider + "\x00" + local date "2006-01-02"` |

- `collapse(query)` folds internal runs of whitespace to one space and trims — the same
  question typed with different spacing must hit.
- The **provider is in the search key** on purpose: Tavily's results differ from native
  ones, so mixing them would silently serve the wrong ranking after a provider switch.
  The page key deliberately has **no** provider: page text is the page text.
- The date in the answer key expires a cached synthesis at local midnight regardless of
  TTL. That is cheap insurance for anything time-sensitive ("latest release of X").

### 3. TTLs (defaults; all configurable)

| Kind | Default | Rationale |
|---|---|---|
| `search` | 1 h | rankings shift fast; cheap to redo compared with answer cost |
| `page` | 24 h | body text is stable; the big win for the pipeline |
| `answer` | 6 h | the expensive artefact; 6 h covers a working session |

Bounded at `1 min .. 7 days` (`10080` minutes). Stored as minutes in `search_config`
(matching how `fetchTopK`/`pageChars` are already stored as ints), converted to
`time.Duration` at the boundary.

### 4. Search decorator: `internal/search/cache.go`

```go
func WithCache(b Backend, c *webcache.Cache) Backend
```

A thin `search.Backend` that:

- `Search`: unless `IsBypass(ctx)`, build the key and try `Get` → unmarshal
  `[]SearchResult`; on hit, return it (copy). On miss, call the inner backend, and on
  success + non-empty marshal and `Put`.
- `FetchPage`: same with `PageContent`.
- `Name()`: delegated.

**Placement: above `SwitchableBackend`, not inside a backend.**

```
tool.WebSearchTool ─┐
tool.FetchPageTool ─┼─→ search.WithCache(sw) ─→ search.SwitchableBackend ─→ fallback(native|chrome|safari, tavily)
LoopRunner.SearchBridge ─┘
```

That single move gives us all three properties at once: shared across tools, survives
`Set` (provider switch), survives `Set` for slider edits. `searchSwitch` keeps its type
so `handleSetSearchConfig` needs no change.

The leaf `ttlCache` layers stay — Tavily's search→fetch prepopulation
(`tavily.go:117-133`, pinned by `TestTavilyCachesSearchAndPrepopulatesFetchCache`) is
still useful below the decorator, and they absorb repeated hits within one request. But
they gain an entry cap and LRU eviction to close the unbounded-map leak. `nativeCacheTTL`
stays as the in-process L0.

### 5. Answer cache in `DeepSearchTool`

`DeepSearchTool` gains `Cache *webcache.Cache` (nil = off) and one new parameter,
`fresh` (boolean, default false, "ignore any cached answer and research the question
again"). `Execute`:

1. build `fullQuery` as today;
2. unless `fresh` (or a nil cache), `Get(KindAnswer, …)` → return the stored answer
   immediately;
3. otherwise run the pipeline as today; on success, `Put` the answer with the answer TTL.

The cached answer is stored verbatim, so its `Sources` list and shape are unchanged. When
the answer comes from the cache, prepend nothing to the body — instead append one line
at the end: `_Served from cache, researched <date>._` so a stale answer is never
mistaken for a fresh one. (Optional; drop it if it reads as noise in the transcript.)

Note: adding a parameter to `deep_search` churns the Anthropic prompt cache once for
every existing session (tool definitions lead the cached prefix). That is acceptable and
one-time.

### 6. Config, env, routes

**Migration `internal/db/074_web_cache.sql`:**

```sql
-- +goose Up
CREATE TABLE IF NOT EXISTS web_cache (
    kind       TEXT    NOT NULL,
    key        TEXT    NOT NULL,
    body       BLOB    NOT NULL,
    bytes      INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (kind, key)
);
CREATE INDEX IF NOT EXISTS idx_web_cache_expires ON web_cache (expires_at);
ALTER TABLE search_config ADD COLUMN cache_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE search_config ADD COLUMN cache_search_ttl_minutes INTEGER NOT NULL DEFAULT 60;
ALTER TABLE search_config ADD COLUMN cache_page_ttl_minutes   INTEGER NOT NULL DEFAULT 1440;
ALTER TABLE search_config ADD COLUMN cache_answer_ttl_minutes INTEGER NOT NULL DEFAULT 360;

-- +goose Down
DROP INDEX IF EXISTS idx_web_cache_expires;
DROP TABLE IF EXISTS web_cache;
-- (SQLite cannot drop a column before 3.35; leaving the search_config columns is fine)
```

`SearchConfig` (`internal/session/search_store.go:47-64`) gains
`CacheEnabled bool` (`cacheEnabled`), `CacheSearchTTL`, `CachePageTTL`,
`CacheAnswerTTL` ints (`cacheSearchTTL`/`cachePageTTL`/`cacheAnswerTTL`, minutes).
`normalise()` clamps each to `1..10080` with the defaults above; `GetSearchConfig` and
`SetSearchConfig` add the columns to both `SELECT` and `Scan` in the same edit.
Extend `internal/session/search_store_test.go` with a round-trip + clamp test mirroring
`TestSearchConfigNativeKnobsRoundTrip`.

**Env overrides (env wins over the stored row, mirroring `OGCODE_SEARCH_ENABLED`):**

- `OGCODE_SEARCH_CACHE=off` (also accepts `0`/`false`) — kill switch
- `OGCODE_SEARCH_CACHE_SEARCH_TTL` / `_PAGE_TTL` / `_ANSWER_TTL` — Go durations (`90m`, `48h`)

Resolution lives in one helper next to `buildSearchBackend`
(`internal/server/server.go:1261-1294`), returning `(enabled bool, ttls map[webcache.Kind]time.Duration)`.

**Routes** (`internal/server/routes.go:73-75` neighbourhood):

- `GET /api/search/cache` → `{enabled, entries, bytes, hits, misses, evictions, ttlSeconds:{search,page,answer}}`
- `POST /api/search/cache/clear` → `{deleted: n}`

Server gains `webCache *webcache.Cache`, opened after `globalDB` is available, closed on
shutdown beside `searchSwitch` (`server.go:976-977`).

### 7. Settings UI

`web/src/pages/settings/search.tsx` — add a "Web cache" section under the existing
native-knob sliders:

- toggle "Cache search results, pages and answers" (`cacheEnabled`)
- three minute-valued inputs with helper text and the humanised equivalent
  (`60 min` → "1 hour", `1440` → "24 hours") — search / page / answer
- a read-only stats line (`1,204 entries · 38 MB · hit rate 71%`) fed from
  `GET /api/search/cache`
- a destructive "Clear cache" button posting to `/api/search/cache/clear`
- saves ride the existing `POST /api/search/config` payload (no new save path)

## Phases (each lands green on its own)

### Phase 1 — `internal/webcache` + migration + decorator

Files:
- new `internal/webcache/cache.go`, `internal/webcache/cache_test.go`
- new `internal/db/074_web_cache.sql`
- new `internal/search/cache.go`, `internal/search/cache_test.go`
- `internal/search/native.go` (+ `chromium.go`, `safari.go`, `tavily.go`) — add
  `maxEntries` + LRU eviction to `ttlCache[T]`, keep `TestTTLCacheExpires` passing
- `internal/server/server.go` — open the cache, wrap the switchable for tools + LoopRunner
+ `internal/cli/run.go` — same wrap on the headless path

Tests: TTL expiry with an injected clock; L1 LRU eviction at both caps; L2 persistence
across a reopen; promotion does not extend `expires_at`; bypass reads-but-still-writes;
`WithCache` returns a *copy* (mutating the result must not poison the cache); a failed
inner call is not cached; an empty result is not cached.

### Phase 2 — answer cache + `fresh`

Files: `internal/tool/deep_search.go` (+ test), `internal/server/server.go:717-719`,
`internal/cli/run.go:398` (pass the cache), `internal/agent/search_pipeline.go` only if
the cached-answer note needs a hook (it should not).

Tests: second identical call returns the cached body without invoking `Run` (pin with a
counting fake `DeepSearchFunc`); `fresh:true` invokes `Run`; different model/provider/
query/date is a miss; errors are not cached.

### Phase 3 — config, env, routes, UI

Files: `internal/session/search_store.go` (+ test), `internal/server/config_routes.go`,
`internal/server/routes.go`, `internal/server/search_cache_routes.go` (new),
`web/src/pages/settings/search.tsx`, plus any `web/src/lib/api` type for the config.

Tests: config round-trip + clamp; env override wins; `GET`/`POST` cache routes; disabled
cache records nothing.

### Phase 4 — verification

1. `CGO_ENABLED=1 go build ./internal/... .` and `go test ./internal/...`
   (`agent/skills/golang-cli/assets/examples` is the only permitted local FAIL).
2. `make build`, run the server, and time two identical `deep_search` calls — the second
   should be sub-second with the answer cache on, and should still skip the network with
   `fresh:true` if pages are cached.
3. Restart the process and repeat: the answer still comes back fast (proves L2).
4. `POST /api/search/cache/clear`, repeat: the call is slow again (proves the clear path).
5. Flip the provider in Settings → Models, repeat a cached query: still fast (proves the
   decorator sits above the switchable).
6. `OGCODE_SEARCH_CACHE=off` in the environment: nothing is written (`web_cache` row
   count unchanged across two calls).

## Risks and open questions

- **Cross-project sharing.** `config.db` is machine-wide, so project A's cached page is
  visible to project B. Acceptable for public web content; it would not be for anything
  authenticated. Say so in the settings copy.
- **Staleness.** A 24 h page TTL will serve yesterday's version of a page that changed.
  The answer `fresh` flag and the date in the answer key are the mitigations; document
  both.
- **Disk growth.** 5000 rows / 256 MiB is generous for text; the sweep plus the trim
  keeps it honest, but the numbers are a guess, not a measurement. Revisit after a week
  of real use (`GET /api/search/cache` reports the live figures).
- **Prompt-cache churn** from the new `deep_search` parameter: one-time cost, every
  session.
- **Open:** should `web_search` results be cached at all? They are the cheapest thing
  to redo and the most likely to go stale. Current plan caches them at 1 h; dropping the
  kind entirely is a one-line change if it causes confusion.
- **Open:** should the answer footer be shown to the user at all, or should the cached
  provenance be a debug-only detail?
