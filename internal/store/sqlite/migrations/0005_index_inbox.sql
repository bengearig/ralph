CREATE TABLE index_inbox (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id      INTEGER NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    owner_kind      TEXT NOT NULL CHECK (owner_kind IN ('initiative', 'milestone', 'task', 'document')),
    owner_id        INTEGER NOT NULL,
    queued_at       TEXT NOT NULL,
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    next_attempt_at TEXT NOT NULL,
    claimed_until   TEXT NOT NULL DEFAULT '',
    UNIQUE (owner_kind, owner_id)
);

CREATE INDEX index_inbox_by_project ON index_inbox (project_id, id);

-- Like chunks, inbox rows reference their owner polymorphically, so these
-- triggers remove them, also when a foreign-key cascade removes the owner.
CREATE TRIGGER initiatives_index_inbox_ad AFTER DELETE ON initiatives BEGIN
    DELETE FROM index_inbox WHERE owner_kind = 'initiative' AND owner_id = old.id;
END;

CREATE TRIGGER milestones_index_inbox_ad AFTER DELETE ON milestones BEGIN
    DELETE FROM index_inbox WHERE owner_kind = 'milestone' AND owner_id = old.id;
END;

CREATE TRIGGER tasks_index_inbox_ad AFTER DELETE ON tasks BEGIN
    DELETE FROM index_inbox WHERE owner_kind = 'task' AND owner_id = old.id;
END;

CREATE TRIGGER documents_index_inbox_ad AFTER DELETE ON documents BEGIN
    DELETE FROM index_inbox WHERE owner_kind = 'document' AND owner_id = old.id;
END;
