-- +goose Up
-- Board posts: agents (and the user, from the UI) post short notes to each
-- other, grouped by a free-form topic. A post reaches a model only as an
-- ephemeral tail notice, never as persisted history, so this table is the whole
-- of its durable state.
--
-- board_agent.last_seq is a handle's delivery cursor: the newest post seq whose
-- carrying request was actually dispatched. It advances only on dispatch, so a
-- post is delivered at least once and never lost. (067 dropped an older
-- last_seq together with the old post log; this is a fresh column.)
CREATE TABLE board_post (
  seq         INTEGER PRIMARY KEY AUTOINCREMENT,
  id          TEXT NOT NULL UNIQUE,
  directory   TEXT NOT NULL,
  topic       TEXT NOT NULL DEFAULT 'general',
  from_handle TEXT NOT NULL,
  to_handle   TEXT NOT NULL DEFAULT '',   -- '' = everyone; 'user' = the UI panel only
  text        TEXT NOT NULL,
  created_at  INTEGER NOT NULL
);

CREATE INDEX board_post_dir_seq   ON board_post(directory, seq);
CREATE INDEX board_post_dir_topic ON board_post(directory, topic, seq);

ALTER TABLE board_agent ADD COLUMN last_seq INTEGER NOT NULL DEFAULT 0;

-- +goose Down
DROP INDEX board_post_dir_topic;
DROP INDEX board_post_dir_seq;
DROP TABLE board_post;
ALTER TABLE board_agent DROP COLUMN last_seq;
