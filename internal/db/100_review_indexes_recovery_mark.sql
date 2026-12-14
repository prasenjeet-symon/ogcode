-- +goose Up
-- file_change: the review feed reads a directory's newest changes by id
-- (filechange.Store.List). The two existing indexes order a directory by
-- (path, rev) and by created_at, so that read sorted every row of the
-- directory, diffs included, to return fifty.
CREATE INDEX IF NOT EXISTS file_change_dir_id ON file_change(directory, id);

-- turn_summary: 082 declares idx_turn_summary_session UNIQUE, but a database
-- that ran an earlier draft of 082 holds a plain index under the same name,
-- which CREATE ... IF NOT EXISTS then left alone. Rebuild it as declared.
--
-- Turn numbers can only collide where the index was not unique. The first row
-- of a collision keeps its number and the later ones move to the end of their
-- session, so the rebuild cannot fail and no summary is deleted.
DROP INDEX IF EXISTS idx_turn_summary_session;

UPDATE turn_summary
   SET turn_index = moved.new_index
  FROM (
        SELECT d.id,
               (SELECT MAX(m.turn_index) FROM turn_summary m WHERE m.session_id = d.session_id)
                 + ROW_NUMBER() OVER (PARTITION BY d.session_id ORDER BY d.turn_index, d.time_created, d.id) AS new_index
          FROM (SELECT id, session_id, turn_index, time_created,
                       ROW_NUMBER() OVER (PARTITION BY session_id, turn_index ORDER BY time_created, id) AS copy
                  FROM turn_summary) AS d
         WHERE d.copy > 1
       ) AS moved
 WHERE turn_summary.id = moved.id;

CREATE UNIQUE INDEX idx_turn_summary_session ON turn_summary(session_id, turn_index);

-- maintenance_mark: when a job that runs at every start last ran to the end,
-- so the next start can pick up from there instead of redoing all of it. The
-- first user is the session recovery (session.Store.SessionsToRecover), which
-- read the tail of every interactive session on every start.
CREATE TABLE IF NOT EXISTS maintenance_mark (
    name      TEXT PRIMARY KEY,
    time_done INTEGER NOT NULL
);

-- +goose Down
-- idx_turn_summary_session stays unique: that is what 082 declares.
DROP TABLE IF EXISTS maintenance_mark;
DROP INDEX IF EXISTS file_change_dir_id;
