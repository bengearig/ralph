-- SQLite cannot alter a CHECK constraint, so the table is rebuilt.
CREATE TABLE task_notes_new (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    stable_id  TEXT NOT NULL UNIQUE,
    task_id    INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT NOT NULL CHECK (kind IN ('NOTE', 'KICKBACK', 'ITERATION', 'SUGGESTION')),
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

INSERT INTO task_notes_new (id, stable_id, task_id, kind, body, created_at)
SELECT id, stable_id, task_id, kind, body, created_at FROM task_notes;

-- The old sequence can be past the largest remaining ID; deleted IDs are not reused.
DELETE FROM sqlite_sequence WHERE name = 'task_notes_new';
INSERT INTO sqlite_sequence (name, seq)
SELECT 'task_notes_new', seq FROM sqlite_sequence WHERE name = 'task_notes';

DROP TABLE task_notes;
ALTER TABLE task_notes_new RENAME TO task_notes;

CREATE INDEX task_notes_by_task ON task_notes (task_id, id);
