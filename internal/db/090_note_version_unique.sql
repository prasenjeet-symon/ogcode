-- +goose Up
-- note_version gains the uniqueness its (note_id, version) key always implied:
-- SaveContent/FinalizeBySession allocate version = current+1, so two writers
-- racing between the read and the insert used to both land version N+1. The
-- store now allocates inside one IMMEDIATE transaction; this index is the
-- backstop that turns any future race into an error instead of a duplicate.
-- Existing duplicates (possible under the old read-modify-write) collapse to
-- the most recently inserted row per (note_id, version).
DELETE FROM note_version
WHERE rowid NOT IN (
    SELECT MAX(rowid) FROM note_version GROUP BY note_id, version
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_note_version_unique ON note_version(note_id, version);

-- +goose Down
DROP INDEX IF EXISTS idx_note_version_unique;
