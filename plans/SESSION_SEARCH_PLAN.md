# Session Search Plan (find the conversation you already had, by what it was about)

Status: **proposed, not started** — grounded 2026-11-01 against the tree at that date; every cited
file/line verified by reading it.

Decisions taken by the developer (2026-11-01):

1. **⌘K opens the palette**, quick-open style — VS Code's ⌘P behaviour is the model: one list, fuzzy,
   ↑/↓/↵/esc, sections for what matched where. The sidebar's inline title filter stays, but loses
   the shortcut.
2. **No topic chips in the session rows.** Labels surface only inside palette results; the session
   list keeps its current shape.
3. Planning round only — implementation starts on a later go-ahead (P0 first).
4. **One index row per turn; no merged per-session table** (2026-11-01, after the merge layer was
   measured). Per-turn FTS is the single store, and the remaining work is accuracy in the query and
   the ranker — not a second index. The union candidate rule keeps the cross-turn recall the merge
   layer was buying (57/60 vs 9/60 for a per-turn `AND`), and the measured accuracy wins came from
   best-turn scoring, coverage weighting and a query-side plural fallback. Numbers in **Ranking**.

## Problem

Sessions can now run long, but the app gives the user no reason to keep one alive. The sidebar
search (`web/src/components/session-sidebar.tsx:244-250`) matches **only** `s.title` and `s.model`,
so the only way to find an old conversation is to remember the words in its auto-generated title.
When that fails, the reflex is to start a fresh session — and the context, decisions and half-done
work from the old one are wasted.

The app already knows what each session was about, in three places, none of which the user can
search:

1. **Turn summaries** — one markdown file per turn under `<project>/.ogcode/memory/`
   (`memfile.MemoryDir`, `internal/memfile/memfile.go:51`), each with an LLM-written `Topics:` line
   (`extractTopics`, `internal/memfile/index.go:186`).
2. **Session memory files** — one curated file per conversation at
   `.ogcode/memory/sessions/<SessionKey>.md` (`internal/memfile/memfile.go:124`), written by the
   agent, currently **not indexed at all**.
3. **`session.compaction_summary`** — a rolling LLM gist of the conversation stored on the session
   row (`internal/session/store.go:26,171`), never searched.

Goal: a ⌘K palette that answers "which session was about X?" from those three sources in
milliseconds, and shows *why* each row matched — plus enough "what this session is about" surface in
the session list that starting a second one feels like the wrong move.

## What exists (and what is missing)

| Piece | Where | State |
|---|---|---|
| Session list + title/model filter | `session-sidebar.tsx:244-250` | works, title/model only |
| ⌘K today | `session-sidebar.tsx:96-110` | focuses the sidebar's inline input |
| Linear-style palette, unused | `web/src/components/command-menu.tsx` (173 lines) | `fuzzyMatch:16-25`, arrow nav, overlay; **no importer anywhere** |
| Turn-summary index | `memory_turn_index` (`internal/db/036`, `039`, `040`) | rows: `path, session_id, project_id, labels, created_at, indexed_at` |
| Turn-summary indexing | `memfile.Store.IndexFile` (`internal/memfile/index.go:59`) | called from **one** place: `internal/agent/loop.go:2734`, after a new summary is written |
| Body text in the index | — | **absent**; only the ≤8 topics (`topicLabelCap`, index.go:136) |
| Backfill of pre-existing summaries | `PurgeMissing` (`index.go:111`) | **no caller** — grep finds none; historical turns are invisible to the index |
| Session memory files | `memfile.SessionMemoryPath` (`memfile.go:124`) | on disk, unindexed, rewritten every turn (not immutable) |
| `compaction_summary` | `session/store.go:171` `UpdateCompactionSummary` | in the DB, unsearched |
| FTS5 | `modernc.org/sqlite` (`internal/db/db.go:10`) | **available** — verified 2026-11-01 with a throwaway probe test in `internal/db` (create `fts5` table, insert, `MATCH` → 1 hit, then deleted) |
| Web unit tests | `web/src/**/*.test.tsx` | none exist in the repo — UI is verified against a live server (see HOWTO) |

Two consequences that shape the design:

- **A search built on `memory_turn_index` alone would miss every session older than the day the
  index shipped.** Backfill is not a nice-to-have here; it is the difference between the feature
  working on first run and appearing empty.
- **Memory outlives sessions.** `handleDeleteSession` removes the session memory file
  (`internal/server/session_routes.go:242`) but turn summaries stay on disk, so the search endpoint
  must join against `session` or the palette will offer rows for conversations that no longer exist.

## Design at a glance

```mermaid
flowchart LR
    subgraph disk
      T["turn summaries<br/>.ogcode/memory/*.md"]
      M["session memory<br/>.ogcode/memory/sessions/*.md"]
    end
    subgraph db["project DB (.ogcode/ogcode.db)"]
      S["session<br/>(title, model, compaction_summary)"]
      MS["memory_search<br/>per turn: ref, kind, session_id, labels, body, indexed_at"]
      F["memory_search_fts (FTS5)<br/>title, labels, body"]
    end
    T --> IDX[memfile search indexer]
    M --> IDX
    S --> IDX
    IDX --> MS
    MS --> F
    P["⌘K palette<br/>session-palette.tsx"] -- "GET /api/session/search?q=" --> H[handleSearchSessions]
    H --> F
    H --> MS
    H --> S
    P -- "instant local filter (title/model)" --> L[useSession().sessions]
```

Two-layer search, because they answer different questions at different speeds:

- **Instant layer (client)** — the session list is already in memory (`useSession().sessions`,
  `web/src/context/session.tsx:82`); fuzzy-match title + model on every keystroke, no round trip.
- **Content layer (server)** — debounced (120 ms, ≥2 chars) FTS query over the memory corpus,
  returning per-session hits with labels and a highlighted snippet.

## Data model — migration `073_session_search.sql`

Next free number is 073 (071/072 are cache prices, uncommitted on this branch — re-check
`ls internal/db/0*` before writing the file; goose keys by number only, so a collision silently
skips).

```sql
-- +goose Up
CREATE TABLE IF NOT EXISTS memory_search (
    ref        TEXT PRIMARY KEY,          -- 'turn:<abs path>' | 'memory:<abs path>' | 'session:<id>'
    kind       TEXT NOT NULL,             -- 'turn' | 'memory' | 'session'
    session_id TEXT NOT NULL,             -- attribution; for 'memory' rows the root session key resolves via the file name
    project_id TEXT NOT NULL,
    path       TEXT NOT NULL DEFAULT '',
    title      TEXT NOT NULL DEFAULT '',  -- session title / summary H1
    labels     TEXT NOT NULL DEFAULT '[]',
    body       TEXT NOT NULL DEFAULT '',  -- capped, frontmatter stripped
    created_at INTEGER NOT NULL DEFAULT 0,
    indexed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memory_search_project ON memory_search(project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_memory_search_session ON memory_search(session_id);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_search_fts USING fts5(
    title, labels, body,
    tokenize = 'unicode61 remove_diacritics 2'
);

-- +goose Down
DROP TABLE IF EXISTS memory_search_fts;
DROP TABLE IF EXISTS memory_search;
```

Decisions:

- **New table, not more columns on `memory_turn_index`.** That table is the contract for the agent's
  `memory_map` tool (`internal/tool/memory_map.go:74,83`), whose whole design rests on "one row per
  immutable file, indexed exactly once" (`internal/memfile/index.go:27-30`). Session memory files
  are rewritten every turn, so they need mtime freshness — a different invariant. Keeping them in
  separate tables means neither contract bends.
- **FTS5 rows are mirrored from Go, not by SQL triggers.** Rowids are stable because `memory_search`
  has an implicit integer rowid; `Upsert` does `DELETE FROM memory_search_fts WHERE rowid = (SELECT
  rowid FROM memory_search WHERE ref = ?)` then insert. Keeping the sync in Go makes it testable in
  one place (a trigger would work too; rejected for debuggability).
- **Body cap: 16 KB per document.** Mean live turn body is 4.6 KB (p50 4.0, p90 8.8, max 22.1), and
  **14.3% (222 of 1,552) exceed 8 KB** — the 8 KB this plan first proposed was truncating the later
  half of long sessions, which is where the "what did this become about" evidence sits. 16 KB
  truncates only 9 files and still bounds the index (see Costs).
- **No merged per-session table** (dropped 2026-11-01). It existed to make a two-term query match
  across two turns; the union candidate rule in **Ranking** does that inside one index at zero extra
  storage, and no eval set scored higher with the merged table present. Its 0.78 MB bought nothing
  the ranker could not compute from the per-turn rows.
- **One row per turn also keeps the freshness story trivial.** Session memory files are rewritten
  every turn; they are rows of kind `memory` with an mtime check, with no derived table to rebuild
  afterwards (that rebuild was the `MergeSession` step this plan used to carry).

## Indexer — `internal/memfile/search.go` (new file)

```go
type SearchStore struct{ db *db.DB }

func NewSearchStore(database *db.DB) *SearchStore
func (s *SearchStore) IndexTurn(path string, meta Meta) error         // kind=turn
func (s *SearchStore) IndexSessionMemory(projectDir, sessionID string) error // kind=memory
func (s *SearchStore) IndexSession(sess *session.Session) error       // kind=session: title + compaction_summary
func (s *SearchStore) Delete(ref string) error
func (s *SearchStore) ReindexProject(projectDir string) (ReindexStats, error) // backfill sweep
func (s *SearchStore) RefreshStale(projectDir string) (int, error)    // mtime-based, 'memory' + 'turn' kinds
func (s *SearchStore) Search(projectID, query string, limit int) ([]Hit, error)
```

Wiring:

1. **Incremental (turn)** — `internal/agent/loop.go:2729-2734` already calls `Write` + `IndexFile`;
   add `searchStore.IndexTurn(path, meta)` beside it (same detached goroutine, so synthesising a
   summary never blocks a turn).
2. **Incremental (session memory)** — same goroutine, after the summary write:
   `searchStore.IndexSessionMemory(dir, string(sessionID))`. The file name carries the session key,
   so attribution survives even though the agent writes that file through the ordinary `write` tool.
3. **Incremental (compaction summary)** — `internal/session/store.go:171` is the only writer; call
   `IndexSession` from `internal/agent/loop.go:5051` (the `UpdateCompactionSummary` site) rather than
   making the session store depend on the memory package.
4. **Backfill** — `ReindexProject` walks `MemoryDir(dir)` plus its `sessions/` subdirectory and
   upserts every file whose row is missing or older than the file's mtime. Run it:
   - once per project at server boot, on a detached goroutine (mirrors the upstream-catalog sync
     pattern, `internal/provider/upstream.go`), and
   - lazily from the search handler if the project has never been indexed (`SELECT count(*) = 0`),
     so a fresh process answers correctly on the first keystroke instead of an empty palette.
   Also call the existing `PurgeMissing`/`Delete` sweep for rows whose file is gone *or* whose
   `session_id` has no `session` row.
5. **Freshness** — `RefreshStale` stats only rows of kind `turn`/`memory` for this project: a
   handful of `os.Stat` calls per search (project-scale: hundreds, not millions). This catches an
   agent that edited its session memory file mid-turn.
6. **Nothing derived** — no per-session rebuild, no post-turn merge step. A turn lands one row
   (steps 1 and 2); everything the palette shows per session (label union, matching-turn count,
   best-turn snippet) is computed by the ranker from those rows, so there is no second store that
   can drift out of date.
7. **Ranking lives beside the store** — `rankHits(hits []TurnHit, q Query, now time.Time) []Hit` in
   the same package, pure and table-testable; `Search` is the only caller.

Costs — **measured 2026-11-01** on this project's real corpus (1,552 turn summaries, **445
sessions**, 7.35 MB of body text), with a throwaway probe against `modernc.org/sqlite` + FTS5 (probe
removed afterwards; re-run it if the schema changes):

| Store | Contents | Bytes | Build |
|---|---|---|---|
| **`memory_search` + FTS (per turn)** | ref, title, labels, 16 KB body cap | **23.9 MB** (3.2× the text) | 250–440 ms |
| *(dropped)* per-session FTS, metadata only | title + merged labels + turn titles | 0.78 MB | <50 ms |
| *(rejected)* per-session FTS, bodies concatenated, 8 KB cap | all turns' text | 10.5 MB | — |

23.9 MB is the whole storage bill, and it is the price of the feature. The per-session layer was
cheap on disk (0.78 MB) but stopped earning its place: the union candidate rule reproduces its only
real benefit — cross-turn recall, 57/60 against 9/60 for a per-turn `AND` — from the same rows.

Latency: one `MATCH` is 0.14–1.3 ms; k ≤ 6 per-term queries plus the ≤6 gated singular probes is
3.1 ms worst case (the label set, whose terms are the commonest); snippets ride the same rows. First
backfill of 1,552 files is ~0.4 s of reads + index: still a background goroutine, though the 1–2 s
this plan first guessed at was pessimistic.

## Search API

`GET /api/session/search?q=<query>&limit=20` → registered in `internal/server/routes.go` right above
`r.Route("/session", …)` (line 116) as `r.Get("/session/search", s.handleSearchSessions)`. chi
prefers the static segment over `{sessionID}`; the test below pins that so a future route reshuffle
cannot silently turn search into "session id `search`".

Query building: tokenize as in Ranking step 1, escape `"`, prefix-match each (`"auth"*`). **One
`MATCH` per term, never a multi-term `AND` against the per-turn table** — that is precisely the
shape that loses cross-turn evidence (9/60 vs 57/60, see Ranking). AND happens in Go, over the
intersected per-session sets, where a session qualifies when every term matched in *some* turn.

Response (per **session**, not per hit — a conversation has many turns):

```json
{
  "query": "auth token",
  "results": [
    {
      "sessionId": "ses_01M…",
      "title": "Fix the OGX 401 loop",
      "model": "ogx-claude-sonnet-4.5",
      "updatedAt": 1761950000000,
      "score": 118.4,
      "matchedTurns": 7,
      "source": "memory",
      "labels": ["auth", "ogx", "401"],
      "snippet": "…every \u0002auth\u0003 call came back 401…",
      "turns": [
        { "at": 1761940000000, "labels": ["auth", "401"],
          "snippet": "…the gateway rejected every \u0002auth\u0003 call…" }
      ]
    }
  ]
}
```

- `snippet` comes from `snippet(memory_search_fts, 2, char(2), char(3), '…', 12)` — U+0002/U+0003
  as match sentinels, so the client can split and render `<mark>` without trusting HTML.
- `turns` lists the 3 best-matching turns (the rest is noise); `labels` is the union of those turns'
  `Topics:` labels, by frequency, capped at 8; `matchedTurns` carries the full count so the row can
  say "7 turns about this".
- Hits whose `session_id` has no `session` row are dropped (ghost conversations, see above).
- `limit` is capped at 50; `q` shorter than 2 chars → `400` (`{"error":"query too short"}`) so the
  client never fires a full-corpus scan by accident.
- Teammate folding is **client-side**, reusing the roster the sidebar already keeps
  (`teamsById()`/`ROSTER_CACHE`, `session-sidebar.tsx:230-242`): a hit on a child session is drawn
  under its root row. The server cannot do it — parentage lives in `agent.Board`, not in a column.

## Ranking

**Per-turn rows, session-level answers.** A session's score comes from its **best** matching turn
plus its breadth — not from summing every turn (sum 66.2, best turn 67.8 mixed rank-1). One pure
function, `rankHits`, so a table test can pin the order.

### Accuracy — measured 2026-11-01

Harness: a throwaway Python probe over this project's live corpus (1,552 turn files, 445 sessions,
7.35 MB of body text), scoring **rank-1 / recall@5 / MRR** on five sets built from the corpus itself
— 250 label→session, 150 two-rare-word body queries (df ≤ 25, both words in one turn), 100 two-title-
word, 60 plural-forced (the body queries pluralised), 60 cross-turn (two rare words from two
*different* turns of one session). The probe is deleted; **Tests** makes it a permanent
`TestSearchQuality` so the next ranking change is measured rather than guessed.

| configuration | label | body | title | plural-forced | cross-turn |
|---|---|---|---|---|---|
| naive: single `MATCH … AND`, no expansion | 47.6/72.0/.583 | 80.0/97.3/.872 | 96.0/100/.977 | **6.7**/6.7/.067 | **9/60 found** |
| previous draft (merged session table, summed body) | 47.6/72.0/.583 | 80.0/97.3/.872 | 96.0/100/.977 | 6.7/6.7/.067 | 57/60 |
| **this plan** (union candidates, best turn × coverage, plural fallback) | **48.0/72.4/.586** | **80.7/96.7/.875** | 96.0/100/.977 | **75.0/98.3/.844** | **57/60, rank-1 49** |

Two things that table says plainly:

- **Plurals were the largest single defect.** A user typing `migrations` found the session that says
  `migration` **6.7%** of the time. Query-side singular fallback takes that to 75% and costs 0.6
  points on the exact-word set.
- **Cross-turn recall is candidate generation, not ranking.** A per-turn `AND` returns the right
  session for 9 of 60 cross-turn queries; the union rule returns 57. The merged table was only ever
  buying this, and the union rule buys it from the same rows.

### The recipe

1. **Tokenize** — lowercase, split on non-alphanumerics, drop 1-char terms and stopwords, cap at **6
   terms**. Note `unicode61` splits on `_ - . /` but **not** camelCase (`previewHostDispatch` is one
   token), so an identifier-shaped query stays one term and prefix-matching it is nearly exact.
2. **Candidates, per term** — `SELECT m.session_id, m.rowid, -bm25(memory_search_fts) FROM
   memory_search_fts JOIN memory_search m ON m.rowid = memory_search_fts.rowid WHERE
   memory_search_fts MATCH '"term"*' AND m.project_id = ?`. A session qualifies when **every** term
   matched in **some** turn — the union rule, intersected in Go (k ≤ 6 queries, 0.14–1.3 ms).
3. **Singular fallback, per term** — if the exact variant matched **fewer than 10 sessions**, also
   query the s/es/ies-stripped singular and take the max per row at **weight 0.35** (never the sum).
   The gate matters: always-expanding costs 0.6–4 points on exact-word queries, never expanding
   costs 68 points on plural ones.
4. **Best turn per session** — the row covering the most distinct query terms, tie-broken by summed
   `−bm25`. Its body score is `Σ_t −bm25(row, t)` **× (terms covered in that row / term count)**, so a
   turn matching 2 of 3 terms does not earn full body credit (coverage weighting: 67.4 vs 66.6 mixed,
   cross-turn recall unchanged).
5. **Score** —

   | Contribution | Value |
   |---|---|
   | Body: best turn's term-summed `−bm25` × coverage | dynamic, ≈ +1…15 |
   | Every term appears in **that turn's** `Topics:` labels | +60 |
   | Some terms appear in it | +40 |
   | Every term appears in the session title (only when the query has > 1 term) | +100 |
   | Some terms appear in the title | +50 |
   | Breadth: `4 × min(distinct matching turns, 5)` | +4…20 |
   | Recency: `10 × max(0, 1 − age/30d)` | 0…10 |
   | Pinned (client-side only) | +15, applied in the palette |

   The plateau is flat: 20 sweeps of these weights moved mixed rank-1 inside 56.4–67.4, and every
   "calibrate the bonuses to BM25's scale" variant (body ×5, bonuses 45/30/40/20/6/25) collapsed to
   58.0. **These round numbers are the right shape — do not rescale them.** Recency 30 hurts (64.8 vs
   66.2); 10 is right.

6. **The weights encode the priority order** — body, then labels, title, breadth, recency: "I remember
   a phrase from it" is the weakest signal, "I remember what I called it" beats it, and breadth
   breaks the rest. Sort is stable on `(score desc, updatedAt desc, sessionId)`.

**The breadth bonus is capped at 5 turns, and the reason is long sessions, not overlap.** Neighbouring
`Topics:` sets barely overlap here (mean Jaccard **0.03**, median 0.00), so the cap is not dedupe; it
stops a 64-turn session from outranking a precise 2-turn one on volume alone (one measured query
matched 123 rows inside a single session). The payload still carries the true count, so a row can say
"7 turns about this" without the score counting all 7.

**The label and title bonuses come from the best-body turn**, not from a session-wide union: taking
all three from one row scores 66.4 mixed (label 44.8, title 98.0) against 67.8 when they float free;
floating wins and is simpler.

## UI

### 1. ⌘K palette — `web/src/components/session-palette.tsx` (new)

`command-menu.tsx` is the right *look* but the wrong *shape*: its items are one-line `{label, hint}`
and it owns the query internally (`command-menu.tsx:35`), while a search palette must own the query
in the parent to debounce it to the server. So:

- Extract `fuzzyMatch` into `web/src/lib/fuzzy.ts` and import it from both.
- Behaviour follows VS Code's quick-open: one list, fuzzy over what is loaded, ↑/↓/↵/esc, Enter
  opens the highlighted session and closes the palette, Esc restores the previous focus.
- Build `session-palette.tsx` with the same overlay/animations/CSS variables as `command-menu.tsx`
  (copy the markup, do not fork the styles), but two-line rows: `title` + relative time on line one,
  matched `snippet` with `<mark>` or label chips on line two, plus a small `source` tag
  (`memory` / `turn` / `title`) so the user sees *why* the row is there.
- Mount it once in `AppWrapper` (`web/src/app.tsx:83-116`, next to `ModelSwitchPopup`), so it works
  from every route.
- Rebind ⌘K in `session-sidebar.tsx:96-110` from "focus the sidebar input" to "open the palette".
  The sidebar input keeps working as an inline title filter — it is the cheap path for "I know the
  name". Its `⌘K` `<kbd>` badge (`session-sidebar.tsx:665-667`) becomes the palette hint and the
  input's `placeholder` stays "Search sessions".
- Keyboard: ↑/↓/↵/esc as today; `⌘⇧N` closes the palette and creates a session (⌘N is the browser's).
- Results never block on the network: local title/model matches render immediately; the "Found in
  memory" section fills in a beat later, and an in-flight fetch is aborted on the next keystroke
  (`AbortController`).

### 2. Empty query is the nudge

On open with no query the palette shows, in order:

1. **Continue** — pinned sessions, then the 5 most recently updated, each with its top 2 topic labels
   underneath (`ogcode-pinned-sessions` lives in localStorage, `session-sidebar.tsx:35` — reuse the
   same key through a shared helper).
2. A muted line: "Type to search what each session was about."
3. **New session** as the last, deliberate row.

That last-row placement is the whole behavioural change: continuing is the default, creating is a
choice.

### 3. Topic labels in the session list — **deferred** (developer, 2026-11-01)

Originally this section proposed a chip row under every session title. The developer chose
palette-only for now: the labels still ship in the search payload, they just do not change the
session list. Kept here with the wiring so it can be turned on later without re-doing the audit.

- `internal/server/session_routes.go:23-38` — after `s.store.List(dir)`, one `GROUP BY session_id`
  over `memory_search` (labels summed by frequency) → top 3 labels; attach to the DTO.
- `internal/session/message.go` — add `Topics []string \`json:"topics,omitempty"\`` to `Session`;
  `Get`/`PATCH` leave it empty (`omitempty` keeps those responses byte-identical).
- `web/src/api/client.ts:34` — mirror the field; `session-sidebar.tsx` `sessionRow` renders the chips
  (muted, single line, `truncate`, hidden when the row is narrow).

### 4. Home page resume rail (P4, optional)

`web/src/pages/home.tsx:78-346` is where sessions are born. Under the prompt box, a "Resume" rail:
the 5 most recent sessions with labels, plus a `⌘K` affordance. The new-session prompt stays exactly
where it is — no removal, just a visible alternative.

### 5. Not in v1 (deliberately)

**Pre-prompt overlap warning** ("this looks like your session about X — continue there?"). It is the
strongest anti-duplication lever and the most annoying if wrong; it would also add latency to the
first message of every session. Revisit only after the palette has been used for a while and the
label overlap distribution is known.

## Phases

| # | Scope | Files | Done when |
|---|---|---|---|
| P0 | Corpus + backfill + index | `internal/db/073_session_search.sql`, `internal/memfile/search.go` (+ tests), `internal/agent/loop.go:2729-2734,5051`, `internal/server/server.go:361` | backfill test: seed 3 on-disk summaries into a fresh DB → `ReindexProject` twice → 3 rows, same count both runs, no re-write for an untouched file; cross-turn test: `alpha` in turn 1 and `beta` in turn 2 → one hit, `matchedTurns: 2` |
| P1 | Endpoint + ranking | `internal/server/session_search_routes.go` (new), `internal/server/routes.go:116`, `web/src/api/client.ts` | `GET /api/session/search?q=` returns ranked sessions, 400 on short query, drops ghost sessions; the five ranking pins pass and `TestSearchQuality` prints a baseline no worse than the table in Ranking |
| P2 | Ranking experiments, only if that baseline disappoints | identifier side column (see Rejected) | judged by `TestSearchQuality`, never merged on intuition |
| P3 | ⌘K palette | `web/src/lib/fuzzy.ts`, `web/src/components/session-palette.tsx`, `web/src/app.tsx:83-116`, `session-sidebar.tsx:96-110` | ⌘K opens the palette on every route; recent/pinned on empty query; server hits appear with snippets |
| P4 | Resume rail on home (optional) | `web/src/pages/home.tsx:78-346` | home shows the 5 most recent sessions with labels + a ⌘K affordance |
| P5 | (deferred) topic chips in the list, pre-prompt overlap warning | section 3 above | not planned |

## Tests

Go (`go test ./internal/memfile ./internal/server -run 'Search|Reindex|SessionSearch'`):

- `TestSearchIndexesAllThreeKinds` — turn file, session memory file and a session row land in
  `memory_search` with the right `kind`/`session_id`.
- `TestSearchFindsByBodyAndSnippet` — a term only present in the body returns the session, and the
  snippet carries the U+0002/U+0003 sentinels around it.
- `TestReindexProjectIsIdempotent` — run twice, same rows, `indexed_at` unchanged for untouched files.
- `TestRefreshStaleReindexesARewrittenMemoryFile` — rewrite the file, bump mtime, search finds the
  new content (this is the invariant `memory_turn_index` does not have).
- `TestSearchDropsGhostSessions` — memory rows whose session was deleted never surface.
- `TestSessionSearchRejectsShortQueries` and `TestSessionSearchRanksTitleAboveBody` (two seeded
  sessions, one matching title, one matching body only).
- `TestSearchMergesTermsFromDifferentTurns` — two turn files of one session, `alpha` only in the
  first, `beta` only in the second: `alpha beta` returns that session once (a per-turn `AND` returns
  none) with `matchedTurns: 2`.
- `TestSearchPluralFallbackIsGated` — `migrations` finds the turn that says `migration` (weight
  0.35, not a full match), and the fallback does not fire when the exact term already matched ≥ 10
  sessions, so it cannot reorder a query the index already serves.
- `TestSearchScoresBestTurnNotTheSum` — a session with three weak matching turns loses to a session
  with one strong one, even though the first matched more turns.
- `TestSearchCoverageWeighting` — two turns with equal `−bm25`, one covering 3 of 4 query terms and
  one covering 2 of 4: the 3-term turn ranks first.
- `TestTurnBonusIsCapped` — a session with 12 matching turns gains at most 20 from the breadth
  bonus, and still loses to a title match.
- `TestSearchQuality` — **the eval harness**, skipped unless `OGCODE_SEARCH_EVAL_DIR` names a memory
  corpus: builds the label/body/title/plural/cross-turn sets from the files, prints rank-1 / r@5 /
  MRR per set plus a mixed total. This is the regression gate for every ranking change.
- `TestSessionSearchRouteWinsOverSessionIDParam` — `GET /api/session/search` hits the search handler,
  not `GET /api/session/{sessionID}` with id `search`.

Web: no unit-test harness exists in this repo. Verify against a live server with a throwaway vite
instance proxying `/api` to the running server (HOWTO: "Verify a web change against the live server
without restarting it"), covering: ⌘K opens on `/`, `/session/:id` and `/agents`; empty state shows
pinned + recents; typing a term that exists only in a memory body surfaces the right session with a
highlighted snippet; ↵ navigates; esc closes; `⌘⇧N` creates.

## Rejected alternatives

- **Search the transcript directly (FTS over `part.data`).** The transcript is the largest table in
  the DB and is append-only with no vacuum; indexing it would put tens of MB of tool output under
  FTS and make "what was this about" a keyword lottery against `grep` noise. The memory files are
  the curated layer for exactly this question — that is why they exist.
- **Read the memory files at query time instead of indexing.** Simple (no migration), but it means
  a `readdir` + `os.ReadFile` of hundreds of files per keystroke, and it has no ranking story. Kept
  only as the freshness *check* (`os.Stat`), not as the corpus access path.
- **Extend `memory_turn_index` with a body column.** Bends the agent tool's "immutable, indexed
  once" contract and puts multi-KB text in the table `memory_map` scans per call.
- **Model-based semantic search (embeddings).** The project has no vector store and MEMORY.md is
  explicit that labels are LLM-made, not embeddings. FTS + labels answers "find the session about
  X" well enough at zero infrastructure cost; revisit only on evidence that keyword recall fails.
- **A merged document that concatenates bodies (one FTS row per session holding all its text).**
  Measured 2026-11-01: 10.5 MB at an 8 KB cap — cheaper than the 23.9 MB per-turn store, so storage
  does not rule it out. Recall does. Mean body per session is 16.6 KB, so the cap drops the later
  turns and the merged doc finds **fewer** sessions than per-turn AND already did (`migration
  goose`: 30 vs 45; `session memory`: 199 vs 235). Merging bodies would need a cap larger than any
  session, and at that size BM25's length normalisation penalises exactly the long, rich sessions
  the feature exists to surface. Merging metadata is what "aboutness" actually lives in.
- **A second FTS row per session** (metadata-only merge, the draft this plan carried until
  2026-11-01). 0.78 MB of derived data that bought one thing — cross-turn recall — which the union
  candidate rule reproduces (57/60 vs 9/60 for per-turn `AND`) with no extra storage, and no eval set
  scored higher with it present (label 47.6, body 80.0, title 96.0: the per-turn column of the table in
  Ranking). Removed, not deferred.
- **Index-side stemming** (store stemmed text, query it directly). On a whole-index stem rebuild:
  body 72.7 vs 78.0 plain, and on 74-relevant queries label 35.2 vs 36.8 — it collapses distinct
  identifiers and long-tail words, which is most of this corpus. The plural fix belongs in the
  query, gated on rarity, not in the index.
- **Identifier-aware tokenization** (split camelCase into a second, weighted column). As a
  replacement for the plain index: mixed 56.0 vs 66.2, body 55.3 vs 79.3. As a +0.35 side column:
  mixed 62.8 (+0.15: 64.0), latency 3.5 ms vs 1.3 ms, and **zero** gain on body rank-1/r@5
  (79.3/97.3 either way). Identifier-typed queries got *worse* (13–15/60 rank-1 → 8–11/60). Its one
  real win is candidate breadth on word-form identifiers (`preview host dispatch` 7 → 12 sessions,
  `auto index max files` 77 → 81), so it stays a P2 experiment — candidate generation only,
  unscored — not part of v1.
- **Reciprocal-rank fusion of the per-term lists.** Worst on every set (mixed 62.0, label 40.0): it
  throws away BM25 magnitude, which is exactly what separates a rare-term match from a common one.
- **Per-query max-normalisation** before summing the term lists: 56.4–58.0 mixed. The raw `−bm25` sum
  is already comparable across terms of similar rarity, and the tiered bonuses handle the rest.
- **Cascading AND→union** (use the `AND` pool when it is big enough — ≥ K sessions — else union). At
  K = 5, 10 and 20 it scored identically to plain union (66.6 mixed, 57/60 cross-turn) with more code
  and a threshold nobody could justify. Union always.
- **Boilerplate-turn filtering** (drop turns whose `Topics:` are only greetings/no-ops — 51 of 1,552
  turns). No measurable change (14/15 vs 14/15 on a spot set). Not worth a classifier in the write
  path.
- **Search across projects.** The DB is project-local (`.ogcode/ogcode.db`); cross-project search
  would need a different store. Out of scope.

## Open questions left

1. **Palette scope** — sessions only for v1 (as planned), or does it grow into a general command
   palette later (new session, settings, stop a running turn)? `command-menu.tsx`'s shape suggests a
   general palette was once intended; building session-first keeps v1 small either way.
2. **Resume rail on home** — worth doing in P4, or does the palette alone carry the nudge?

Settled: ⌘K → palette; no chips in the session list; per-turn index only, no merged session table;
plan first, implement later.
