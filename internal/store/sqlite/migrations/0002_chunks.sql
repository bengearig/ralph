CREATE TABLE chunks (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_kind    TEXT NOT NULL CHECK (owner_kind IN ('initiative', 'milestone', 'task', 'document')),
    owner_id      INTEGER NOT NULL,
    initiative_id INTEGER,
    seq           INTEGER NOT NULL,
    text          TEXT NOT NULL,
    content_hash  TEXT NOT NULL,
    model         TEXT NOT NULL DEFAULT '',
    dims          INTEGER NOT NULL DEFAULT 0,
    embedding     BLOB,
    UNIQUE (owner_kind, owner_id, seq)
);

CREATE INDEX chunks_by_model ON chunks (model);
CREATE INDEX chunks_by_initiative ON chunks (initiative_id);

CREATE VIRTUAL TABLE chunks_fts USING fts5 (
    text,
    content = 'chunks',
    content_rowid = 'id',
    tokenize = 'porter unicode61'
);

CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN
    INSERT INTO chunks_fts (rowid, text) VALUES (new.id, new.text);
END;

CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
    INSERT INTO chunks_fts (chunks_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;

CREATE TRIGGER chunks_au AFTER UPDATE OF text ON chunks BEGIN
    INSERT INTO chunks_fts (chunks_fts, rowid, text) VALUES ('delete', old.id, old.text);
    INSERT INTO chunks_fts (rowid, text) VALUES (new.id, new.text);
END;

-- Chunks reference their owner polymorphically, so foreign keys cannot clean
-- them up; these triggers also fire for rows removed by foreign-key cascades.
CREATE TRIGGER initiatives_chunks_ad AFTER DELETE ON initiatives BEGIN
    DELETE FROM chunks WHERE owner_kind = 'initiative' AND owner_id = old.id;
END;

CREATE TRIGGER milestones_chunks_ad AFTER DELETE ON milestones BEGIN
    DELETE FROM chunks WHERE owner_kind = 'milestone' AND owner_id = old.id;
END;

CREATE TRIGGER tasks_chunks_ad AFTER DELETE ON tasks BEGIN
    DELETE FROM chunks WHERE owner_kind = 'task' AND owner_id = old.id;
END;

CREATE TRIGGER documents_chunks_ad AFTER DELETE ON documents BEGIN
    DELETE FROM chunks WHERE owner_kind = 'document' AND owner_id = old.id;
END;

CREATE TRIGGER documents_chunks_scope AFTER UPDATE OF initiative_id ON documents BEGIN
    UPDATE chunks SET initiative_id = new.initiative_id WHERE owner_kind = 'document' AND owner_id = new.id;
END;
