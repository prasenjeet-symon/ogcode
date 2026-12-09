-- +goose Up
-- DB schema audit 2026-12-09 (measured on APFS clones of the live DBs), part 1:
-- the indexes the hot queries actually need, the two redundant ones, and the
-- config-only dead schema. The dead COLUMNS (session.project_id,
-- doc_page_index.keywords) drop in 092 together with the Go changes that stop
-- reading/writing them; dropping a column a live binary still selects would
-- break every running install at upgrade.
--
-- message: ActiveDays' message branch (session/activity.go) filters
-- time_created after joining on session_id, and ListStepUsage orders a
-- session's steps by time_created. (session_id, id) served both badly — the
-- planner picked it and temp-b-tree sorted (498 ms for ActiveDays). This
-- covering index serves the range + ordering directly (39 ms measured).
-- GetMessages still pages by id within a session, which this index also
-- covers as a prefix scan ordered by id within equal timestamps; the old
-- (session_id, id) index is kept for that path and for the FK cascade.
CREATE INDEX IF NOT EXISTS idx_message_session_time ON message(session_id, time_created, id);
--
-- usage_event: Summarize GROUPs BY provider/host/model/project/day over
-- time ranges (all-time ~688 ms cold on 306k rows), then runs DISTINCT +
-- COUNT(DISTINCT) passes over session_id for the same period. One covering
-- index in (time_created, provider, host, model, project, session_id, …)
-- order serves the range, the grouping columns and both session passes
-- without touching the table (360 ms measured). idx_usage_event_time, its
-- strict prefix, is redundant once this lands. (project, time_created)
-- serves the project-scoped Summarize/DailyEffective filter (33 → 2.2 ms).
CREATE INDEX IF NOT EXISTS idx_usage_event_time_cover
    ON usage_event(time_created, provider, host, model, project, session_id,
                   input, output, reasoning, cache_read, cache_write);
CREATE INDEX IF NOT EXISTS idx_usage_event_project_time ON usage_event(project, time_created);
DROP INDEX IF EXISTS idx_usage_event_time;
--
-- turn_summary: the upsert lookup filters (session_id, request_id)
-- (turn_summary_store.go); only (session_id, turn_index) existed.
CREATE INDEX IF NOT EXISTS idx_turn_summary_request ON turn_summary(session_id, request_id);
--
-- board_agent: roster lists filter directory and sort by
-- (created_at, handle); children lists additionally filter spawned_by.
-- Both temp-b-tree sorted. ~0.05 MB each at current row counts.
CREATE INDEX IF NOT EXISTS idx_board_agent_dir_spawned ON board_agent(directory, spawned_by, created_at, handle);
CREATE INDEX IF NOT EXISTS idx_board_agent_dir_created ON board_agent(directory, created_at, handle);
--
-- note: RecoverStuckNotes filters status = 'generating' at startup. One row
-- today, but the scan is over the whole table and the index is trivial.
CREATE INDEX IF NOT EXISTS idx_note_status ON note(status, directory, time_updated);
--
-- note_version: idx_note_version_note(note_id) is a strict prefix of the
-- UNIQUE (note_id, version) from 090 — pure write cost on every version row.
DROP INDEX IF EXISTS idx_note_version_note;
--
-- Dead schema, config-only: call_node/call_edge/callgraph_* exist only in
-- config.db (0 rows, zero Go references — created by migrations from a branch
-- that never landed in this tree). permission_request (001) has been empty
-- and unreferenced in both DBs since the beginning; the live permission flow
-- is question/ + permission_grant. All verified 0 rows in both live DBs at
-- audit time; the drops below are unconditional, matching every other goose
-- Down in this folder. search_config.youcom_api_key (also config-only, empty,
-- zero references) drops in 092's Go half — see below.
DROP INDEX IF EXISTS idx_call_edge_callee;
DROP INDEX IF EXISTS idx_call_edge_caller;
DROP INDEX IF EXISTS idx_call_edge_directory;
DROP INDEX IF EXISTS idx_call_node_directory;
DROP INDEX IF EXISTS idx_call_node_kind;
DROP INDEX IF EXISTS idx_call_node_package;
DROP TABLE IF EXISTS call_edge;
DROP TABLE IF EXISTS call_node;
DROP TABLE IF EXISTS callgraph_agent_config;
DROP TABLE IF EXISTS callgraph_config;
DROP TABLE IF EXISTS permission_request;
-- search_config.youcom_api_key drops in 092's Go half (registered in db.go):
-- the column exists only on legacy config.db installs, and a bare
-- ALTER ... DROP COLUMN would fail every fresh DB where it never existed.
--
-- ANALYZE was never run on either DB (no sqlite_stat1): the planner has had
-- no statistics for the life of this schema. Populate them now; db.Open
-- re-runs ANALYZE when the stats are missing or stale (see db.go).
ANALYZE;

-- +goose Down
DROP INDEX IF EXISTS idx_note_status;
DROP INDEX IF EXISTS idx_board_agent_dir_created;
DROP INDEX IF EXISTS idx_board_agent_dir_spawned;
DROP INDEX IF EXISTS idx_turn_summary_request;
DROP INDEX IF EXISTS idx_usage_event_project_time;
DROP INDEX IF EXISTS idx_usage_event_time_cover;
CREATE INDEX IF NOT EXISTS idx_usage_event_time ON usage_event(time_created);
DROP INDEX IF EXISTS idx_message_session_time;
CREATE INDEX IF NOT EXISTS idx_note_version_note ON note_version(note_id);
-- The dropped tables/column are not recreated: they held no rows on any
-- install this migration has been verified against, and recreating empty
-- dead schema on downgrade would only re-create the drift being removed.
