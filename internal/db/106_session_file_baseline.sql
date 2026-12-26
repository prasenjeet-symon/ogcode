-- +goose Up
-- The before-bytes at a session's FIRST mutation of a file: the baseline the
-- session Changes panel diffs the current disk state against. INSERT OR
-- IGNORE (first writer wins), so a later mutation in the same session never
-- overwrites these bytes. Content is empty when existed is 0 (the file did
-- not exist at first touch). No foreign key on session_id, like file_change:
-- the baseline is history and outlives its session.
CREATE TABLE file_change_baseline (
  directory  TEXT NOT NULL,
  session_id TEXT NOT NULL,
  path       TEXT NOT NULL,
  existed    INTEGER NOT NULL DEFAULT 0,
  content    TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (directory, session_id, path)
);

CREATE INDEX file_change_baseline_session ON file_change_baseline(directory, session_id);

-- +goose Down
DROP INDEX file_change_baseline_session;
DROP TABLE file_change_baseline;
